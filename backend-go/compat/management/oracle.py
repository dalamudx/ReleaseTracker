"""Record the released admin list/detail response on a disposable instance; no worker."""

import asyncio
import json
import secrets
from pathlib import Path
import shutil
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import (
    AggregateTracker,
    TrackerSource,
    Credential,
    LoginRequest,
    ReleaseChannel,
    Release,
)
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.storage import sqlite_selection
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    root = Path("/replay")
    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(admin.id, pwd_context.hash(password))
        _, pair = await auth.login(LoginRequest(username="admin", password=password))
        (root / "access").write_text(pair.access_token)
        await store.create_credential(
            Credential(name="fixture-name", type="github", token="fixture-pair-only")
        )
        for name, desc, kind, repo, enabled in [
            ("beta", "Comment Needle", "github", "org/one", True),
            ("Alpha", "first", "container", "nginx", True),
            ("版本跟踪", "例子", "gitea", "CaseOrg/二", False),
            ("a_b", "underscore", "github", "wild/path", True),
        ]:
            sources = [
                TrackerSource(
                    source_key="origin",
                    release_channels=[
                        ReleaseChannel(
                            name="stable", release_channel_key="stable", type="release"
                        )
                    ]
                    if kind in {"container", "gitea"}
                    else [],
                    source_type=kind,
                    source_config={"registry": "registry.invalid", "image": repo}
                    if kind == "container"
                    else {"repo": repo},
                )
            ]
            if name == "Alpha":
                sources.append(
                    TrackerSource(
                        source_key="diag",
                        source_type="container",
                        source_rank=1,
                        source_config={
                            "image": "haproxy",
                            "registry": "registry.invalid",
                        },
                        release_channels=[
                            ReleaseChannel(name="stable", release_channel_key="mixed"),
                            ReleaseChannel(
                                name="canary",
                                release_channel_key="extract",
                                include_pattern=r"build-(?P<version>[a-z]+)-(?P<revision>\d+)",
                            ),
                            ReleaseChannel(
                                name="beta",
                                release_channel_key="hash",
                                include_pattern=r"^[0-9a-f]{8}$",
                            ),
                            ReleaseChannel(
                                name="stable",
                                release_channel_key="pin",
                                include_pattern=r"^latest$",
                            ),
                        ],
                    )
                )
                sources.append(
                    TrackerSource(
                        source_key="notes-only",
                        source_type="github",
                        source_rank=2,
                        enabled=False,
                        source_config={"repo": "org/NestedSource"},
                    )
                )
            await store.create_aggregate_tracker(
                AggregateTracker(
                    name=name, enabled=enabled, description=desc, sources=sources
                )
            )
        db = await store._get_connection()
        alpha = await store.get_aggregate_tracker("Alpha")
        src = alpha.sources[0]
        sha = "sha256:" + "a" * 64
        item = Release(
            tracker_name="Alpha",
            tracker_type="container",
            version="1.2.3",
            tag_name="1.2.3",
            name="fixture",
            url="https://registry.invalid/nginx",
            commit_sha=sha,
            artifact_digest=sha,
        )
        run = await store.create_source_fetch_run(src.id, trigger_mode="manual")
        await store.append_source_history_for_run(
            run, src, [item], aggregate_tracker_id=alpha.id
        )
        await store.finalize_source_fetch_run(
            run, status="success", fetched_count=1, filtered_in_count=1
        )
        # Capture audit history separately from the inventory used for channel selections.
        h = (
            await (
                await db.execute(
                    "SELECT id FROM source_release_history WHERE tracker_source_id=?",
                    (src.id,),
                )
            ).fetchone()
        )[0]
        await store.upsert_tracker_release_history(
            alpha.id, item, primary_source_release_history_id=h, source_type="container"
        )
        other = await store.get_aggregate_tracker("beta")
        git = other.sources[0]
        for idx, v in enumerate(["v1.0", "v2.0", "v3.0-rc1"]):
            release = Release(
                tracker_name=other.name,
                tracker_type="github",
                version=v,
                tag_name=v,
                name="test " + v,
                url="",
                commit_sha="commit-" + str(idx),
                prerelease=idx == 2,
                body="audit body",
            )
            r = await store.create_source_fetch_run(git.id, trigger_mode="manual")
            written = await store.append_source_history_for_run(
                r, git, [release], aggregate_tracker_id=other.id
            )
            await store.finalize_source_fetch_run(
                r, status="success", fetched_count=1, filtered_in_count=1
            )
            await store.upsert_tracker_release_history(
                other.id,
                release,
                primary_source_release_history_id=next(iter(written.values())),
                source_type="github",
            )
        await sqlite_selection.refresh_selections(store, alpha)
        ds = next(s for s in alpha.sources if s.source_key == "diag")
        await sqlite_selection.save_candidates(
            store,
            ds,
            [],
            listed_tags=[
                "latest",
                "1.2",
                "2",
                "1.2-alpine",
                "build-abc-3",
                "xbuild-abc-4",
                "ab12cd34",
            ],
            commit=True,
        )
        await db.execute(
            "INSERT INTO trackers(name,type,interval,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES('Alpha','container',12,4,30,1,'graphql_first','2026-01-01','2026-01-01')"
        )
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        app = FastAPI()
        from releasetracker.scheduler import ReleaseScheduler
        from releasetracker.services.fetch_tasks import FetchTasks

        scheduler = ReleaseScheduler(store)
        scheduler.fetch_tasks = FetchTasks(store, scheduler)
        app.state.scheduler = scheduler
        app.include_router(trackers.router)
        app.dependency_overrides[trackers.get_storage] = lambda: store
        app.state.system_key_manager = keys
        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://isolated",
            headers={"Authorization": "Bearer " + pair.access_token},
        ) as client:
            for skip, limit, search in [
                (0, 20, ""),
                (0, 1, ""),
                (1, 2, ""),
                (90, 2, ""),
                (0, 0, ""),
                (-1, 2, ""),
                (0, -1, ""),
                (0, 20, "  NeEdLe  "),
                (0, 20, "二"),
                (0, 20, "NOTES-ONLY"),
                (0, 20, "NestedSource"),
                (0, 20, "github"),
                (0, 20, "a_b"),
                (0, 20, "%"),
                (0, 20, "missing"),
                (0, 20, "repo"),
            ]:
                response = await client.get(
                    "/api/trackers", params=dict(skip=skip, limit=limit, search=search)
                )
                response.raise_for_status()
                page = response.json()
                assert page["skip"] == skip and page["limit"] == limit
                cases.append(dict(skip=skip, limit=limit, search=search, page=page))
            details = {}
            for item in cases[0]["page"]["items"]:
                url = "/api/trackers/" + item["name"]
                detail = await client.get(url)
                config = await client.get(url + "/config")
                assert (
                    detail.status_code == config.status_code == 200
                    and detail.json() == config.json()
                )
                details[item["name"]] = detail.json()
            history = []
            for tracker_name, query in [
                ("Alpha", ""),
                ("beta", ""),
                ("beta", "?skip=1&limit=1"),
                ("beta", "?skip=-2&limit=1"),
                ("beta", "?limit=-1"),
                ("beta", "?prerelease=true"),
                ("beta", "?prerelease=off&search=TEST"),
                ("beta", "?limit=200"),
                ("beta", "?search=no-match"),
                ("a_b", ""),
                ("missing", ""),
                ("beta", "?prerelease=bad"),
            ]:
                url = "/api/trackers/" + tracker_name + "/releases/history" + query
                response = await client.get(url)
                history.append(
                    dict(url=url, code=response.status_code, body=response.json())
                )
            assert (
                len(history[0]["body"]["items"]) == 1
                and len(history[1]["body"]["items"]) == 3
            )
            diagnostics = []
            for tracker_name, tail in [
                ("Alpha", f"tracker_source_id={ds.id}&channel_key={key}")
                for key in ["mixed", "extract", "hash", "pin", "missing"]
            ] + [
                (
                    "Alpha",
                    f"tracker_source_id={ds.id}&channel_key=extract&offset=1&limit=1",
                ),
                ("Alpha", f"tracker_source_id={ds.id}&channel_key=extract&search=ABC"),
                ("beta", f"tracker_source_id={ds.id}&channel_key=mixed"),
                ("missing", f"tracker_source_id={ds.id}&channel_key=mixed"),
                ("Alpha", ""),
                ("Alpha", "tracker_source_id=0&channel_key=&limit=101"),
                ("Alpha", "tracker_source_id=bad&channel_key=a&offset=-1"),
            ]:
                url = "/api/trackers/" + tracker_name + "/selection-diagnostics?" + tail
                resp = await client.get(url)
                diagnostics.append(
                    dict(url=url, code=resp.status_code, body=resp.json())
                )
            assert (
                diagnostics[0]["body"]["reason"] == "incomparable_versions"
                and diagnostics[1]["body"]["affected_count"] == 2
                and diagnostics[2]["body"]["affected_count"] == 1
            )
            missing = await client.get("/api/trackers/missing/config")
            assert missing.status_code == 404
            # These edits remove no source that has an executor binding. Keep that separate policy gate isolated.
            edits = []
            url = "/api/trackers"
            name = "editable"
            path = url + "/" + name
            src = dict(
                source_key="image",
                source_type="container",
                source_config=dict(registry="registry.invalid", image="nginx"),
                release_channels=[
                    dict(
                        release_channel_key="stable",
                        name="stable",
                        include_pattern=r"^1\.",
                    )
                ],
            )
            body = dict(name=name, primary_changelog_source_key="image", sources=[src])
            good = body | dict(
                interval=62,
                fetch_limit=3,
                description="edited",
                sources=[
                    src
                    | dict(
                        release_channels=[
                            dict(
                                release_channel_key="stable",
                                name="stable",
                                include_pattern=r"^(?=2)2\.",
                            )
                        ]
                    )
                ],
            )
            bad = body | dict(
                sources=[
                    src
                    | dict(
                        release_channels=[
                            dict(
                                release_channel_key="stable",
                                name="stable",
                                exclude_pattern="[",
                            )
                        ]
                    )
                ]
            )
            for label, method, endpoint, data, code in [
                ("create", "POST", url, body, 200),
                ("duplicate", "POST", url, body, 400),
                ("edit-rules", "PUT", path, good, 200),
                ("rename", "PUT", path, body | {"name": "different"}, 400),
                ("config", "GET", path + "/config", None, 200),
                # Released 1.1.19 saves this; Go intentionally rejects it before mutation.
                ("invalid-pattern", "PUT", path, bad, 200),
                ("delete-unbound", "DELETE", path, None, 200),
                ("deleted", "GET", path, None, 404),
            ]:
                response = (
                    await client.request(method, endpoint, json=data)
                    if data is not None
                    else await client.request(method, endpoint)
                )
                assert response.status_code == code, (
                    label,
                    response.status_code,
                    response.text,
                )
                edits.append(
                    dict(
                        label=label,
                        method=method,
                        path=endpoint,
                        input=data,
                        code=code,
                        body=response.json(),
                    )
                )
            first, edited, after = edits[0]["body"], edits[2]["body"], edits[4]["body"]
            assert (
                first["sources"][0]["id"] == edited["sources"][0]["id"]
                and after == edited
                and after["fetch_limit"] == 3
                and after["sources"][0]["release_channels"][0]["include_pattern"]
                == r"^(?=2)2\."
            )
            checks = []
            for i, (name, mode) in enumerate(
                [
                    ("Alpha", "bearer"),
                    ("Alpha", "bearer"),
                    ("missing", "bearer"),
                    ("版本跟踪", "bearer"),
                    ("Alpha", "no-csrf"),
                    ("Alpha", "running"),
                    ("Alpha", "revoked"),
                ]
            ):
                if mode == "running":
                    assert (await store.tasks.claim("fetch"))["kind"] == "fetch"
                if mode == "revoked":
                    await db.execute("DELETE FROM sessions")
                    await db.commit()
                path = "/api/trackers/" + name + "/check"
                req = client.build_request("POST", path)
                if mode == "no-csrf":
                    del req.headers["authorization"]
                    req.headers["cookie"] = "releasetracker-access=" + pair.access_token
                res = await client.send(req)
                checks.append(
                    dict(name=name, mode=mode, code=res.status_code, body=res.json())
                )
                assert res.status_code == [202, 202, 400, 400, 403, 202, 401][i]
            assert (
                checks[0]["body"]["task_id"]
                == checks[1]["body"]["task_id"]
                == checks[5]["body"]["task_id"]
                and checks[5]["body"]["status"] == "running"
            )
        (root / "admin.json").write_text(
            json.dumps(
                dict(
                    cases=cases,
                    details=details,
                    history=history,
                    checks=checks,
                    edits=edits,
                    diagnostics=diagnostics,
                    missing=missing.json(),
                )
            )
        )
        print(
            f"{len(cases)} released tracker pages and {len(details)} detail/config pairs"
        )
    finally:
        await store.close()


asyncio.run(main())
