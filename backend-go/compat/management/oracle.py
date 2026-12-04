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
        await sqlite_selection.refresh_selections(store, alpha)
        await db.execute(
            "INSERT INTO trackers(name,type,interval,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES('Alpha','container',12,4,30,1,'graphql_first','2026-01-01','2026-01-01')"
        )
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        app = FastAPI()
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
            missing = await client.get("/api/trackers/missing/config")
            assert missing.status_code == 404
        (root / "admin.json").write_text(
            json.dumps(dict(cases=cases, details=details, missing=missing.json()))
        )
        print(
            f"{len(cases)} released tracker pages and {len(details)} detail/config pairs"
        )
    finally:
        await store.close()


asyncio.run(main())
