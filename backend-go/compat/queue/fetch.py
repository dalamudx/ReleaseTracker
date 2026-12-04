"""Record fetch enqueue and drift through the released service, without a scheduler or any network operation."""

import asyncio
import json
import shutil
import subprocess
from pathlib import Path
from types import SimpleNamespace
from releasetracker.services.repository_webhooks import (
    RepositoryWebhookInput,
    RepositoryEvent,
)
from releasetracker.webhook_scheduler import RepositoryWebhookScheduler
from releasetracker.models import (
    AggregateTracker,
    TrackerSource,
    ReleaseChannel,
    Credential,
)
from releasetracker.services.fetch_tasks import FetchTasks
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.storage.sqlite import SQLiteStorage


async def fetch_outcomes(root, original, keys):
    import httpx
    from unittest.mock import patch
    from releasetracker.scheduler import ReleaseScheduler
    from releasetracker.storage import sqlite_selection
    from releasetracker.services.task_queue import TaskQueue

    parent = root / "outcomes"
    parent.mkdir()
    path = parent / "reference.db"
    await original.execute("VACUUM INTO ?", (str(path),))
    store = SQLiteStorage(str(path), keys)
    cases = []
    try:
        db = await store._get_connection()
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="settlement",
                sources=[
                    TrackerSource(
                        source_key=k,
                        source_type="github",
                        source_config={"repo": "org/" + k},
                    )
                    for k in ("a", "b")
                ],
            )
        )
        service = FetchTasks(store, ReleaseScheduler(store))
        task_queue = TaskQueue(store.tasks, None)
        save = sqlite_selection.save_candidates
        observations = store.save_source_observations
        real_client = httpx.AsyncClient
        for label, a, b in [
            ("empty", [], []),
            ("first", ["1.0"], ["0.5"]),
            ("repeated", ["1.0"], ["0.5"]),
            ("body-only", ["1.0"], ["0.5"]),
            ("new-alias", ["1.0", "stable"], ["0.5"]),
            ("partial", ["2.0"], 503),
            ("recheck-a", ["2.0"], None),
            ("mixed-errors", 503, 403),
            ("retry-delay", 429, 503),
            ("recovered", ["2.0"], ["0.5"]),
        ]:
            selected = [
                s for s in tracker.sources if (s.source_key == "a" or b is not None)
            ]
            receipt = await service.enqueue(
                tracker.name, source_ids=[s.id for s in selected]
            )
            # Advance only this fixture receipt past a released retry deadline.
            await db.execute(
                "UPDATE tasks SET due_at=0 WHERE id=? AND state='retry_wait'",
                (receipt["task_id"],),
            )
            await db.commit()
            task = await store.tasks.claim("fetch")
            assert task["id"] == receipt["task_id"]
            dest = parent / label
            dest.mkdir()
            await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
            shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
            assert await store.tasks.start_attempt(task)
            inputs = {
                s.id: dict(
                    id=s.id,
                    kind="github",
                    status=200,
                    retry_after=0,
                    items=[],
                    observed=[],
                )
                for s in selected
            }
            values = {"a": a, "b": b}

            def reply(req):
                key = req.url.path.split("/")[3]
                value = values[key]
                s = next(s for s in selected if s.source_key == key)
                entry = inputs[s.id]
                if isinstance(value, int):
                    entry["status"] = value
                    entry["retry_after"] = (
                        90 if value == 503 else 180 if value == 429 else 0
                    )
                    return httpx.Response(
                        value, headers={"Retry-After": str(entry["retry_after"])}
                    )
                if "/commits/" in req.url.path:
                    return httpx.Response(
                        200,
                        json={
                            "sha": ("a1" if key == "a" else "b1")
                            if not req.url.path.endswith("/2.0")
                            else "a2"
                        },
                    )
                return httpx.Response(
                    200,
                    json=[
                        {
                            "tag_name": v,
                            "name": v,
                            "body": label if label == "body-only" else "ok",
                            "html_url": "https://github.com/org/"
                            + key
                            + "/releases/"
                            + v,
                        }
                        for v in value
                    ],
                )

            async def capture_candidates(st, s, items, **kw):
                inputs[s.id]["items"] = [v.model_dump(mode="json") for v in items]
                return await save(st, s, items, **kw)

            async def capture_obs(p, s, items, **kw):
                inputs[s.id]["observed"] = [v.model_dump(mode="json") for v in items]
                return await observations(p, s, items, **kw)

            with (
                patch(
                    "httpx.AsyncClient",
                    side_effect=lambda **kw: real_client(
                        transport=httpx.MockTransport(reply), **kw
                    ),
                ),
                patch.object(sqlite_selection, "save_candidates", capture_candidates),
                patch.object(store, "save_source_observations", capture_obs),
            ):
                out = await service.execute(task)
            attempt_result = out.result.copy()
            await task_queue._finish(task, out)
            saved = await store.tasks.get(task["id"])
            status = dict(
                await (
                    await db.execute(
                        "SELECT type,enabled,last_version,error FROM tracker_status WHERE name=?",
                        (tracker.name,),
                    )
                ).fetchone()
            )
            cases.append(
                dict(
                    label=label,
                    inputs=list(inputs.values()),
                    state=out.state,
                    code=out.code,
                    result=attempt_result,
                    retryable=out.retryable,
                    retry_after=out.retry_after,
                    status=status,
                    terminal=saved["state"],
                    stored=saved["result"],
                    attempts=saved["attempts"],
                )
            )
            print(f"released outcome {label}: {out.state} / {saved['state']}")
        (parent / "cases.json").write_text(json.dumps(cases))
    finally:
        await store.close()


async def started_fetch(root, store, db):
    """Pause a real released GitHub fetch at its mock transport, after durable start_attempt."""
    import httpx, time
    from unittest.mock import patch
    from releasetracker.scheduler import ReleaseScheduler
    from releasetracker.services.task_queue import TaskQueue

    sched = ReleaseScheduler(store)
    service = FetchTasks(store, sched)
    dispatcher = RepositoryWebhookScheduler(store, None, None)
    dispatcher.fetch_tasks = service
    for label in ("upstream-503", "delete-in-flight", "disable-in-flight"):
        t = await store.create_aggregate_tracker(
            AggregateTracker(
                name=label,
                sources=[
                    TrackerSource(
                        source_key="git",
                        source_type="github",
                        source_config={"repo": "org/" + label},
                    )
                ],
            )
        )
        sid = t.sources[0].id
        h = await store.webhooks.save(
            RepositoryWebhookInput(
                tracker_source_id=sid,
                provider="github",
                enabled=True,
                secret="synthetic-during-fetch",
            )
        )
        await store.webhooks.receive(
            h,
            "event-" + label,
            "body-" + label,
            RepositoryEvent(
                kind="release",
                action="published",
                repository={"full_name": "org/" + label},
            ),
            "",
            now=1,
        )
        await dispatcher.tick()
        c = await store.tasks.claim("fetch")
        assert c["payload"]["source_ids"] == [sid] and await service.prepare(c) is None
        assert await store.tasks.start_attempt(c)
        calls = []

        async def reply(req):
            calls.append(req.url.path)
            assert req.url.path.startswith("/repos/org/" + label + "/")
            if req.url.path.endswith("/releases"):
                if label == "upstream-503":
                    return httpx.Response(503, headers={"Retry-After": "90"})
                assert (
                    await (
                        await db.execute(
                            "SELECT count(*) FROM source_fetch_runs WHERE tracker_source_id=? AND status='running'",
                            (sid,),
                        )
                    ).fetchone()
                )[0] == 1
                if label == "delete-in-flight":
                    await store.webhooks.delete(h["id"])
                else:
                    await store.webhooks.save(
                        RepositoryWebhookInput(
                            tracker_source_id=sid,
                            provider="github",
                            enabled=False,
                            secret="synthetic-during-fetch",
                        ),
                        h["id"],
                    )
                dest = root / label
                dest.mkdir()
                await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
                shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
                return httpx.Response(
                    200,
                    json=[
                        {
                            "tag_name": "v2.0",
                            "html_url": "https://github.com/org/"
                            + label
                            + "/releases/v2.0",
                        }
                    ],
                )
            return httpx.Response(200, json={"sha": "1234"})

        client = httpx.AsyncClient(transport=httpx.MockTransport(reply))
        before = time.time()
        with patch("httpx.AsyncClient", return_value=client):
            out = await service.execute(c)
        tq = TaskQueue(store.tasks, None)
        await tq._finish(c, out)
        saved = await store.tasks.get(c["id"])
        assert saved["attempts"] == 1
        if label == "upstream-503":
            assert (
                out.code == "upstream_http_503"
                and out.retryable
                and out.retry_after == 90
                and saved["state"] == "retry_wait"
                and before + 90 <= saved["due_at"] <= time.time() + 90
            )
            assert not await store.get_tracker_current_releases(t.id)
            await store.webhooks.delete(h["id"])
        else:
            assert saved["state"] == "succeeded"
            assert bool(await service.requests(c)) == (label == "disable-in-flight")
            rows = await store.get_tracker_current_releases(t.id)
            assert [r.tag_name for r in rows] == ["v2.0"]
            assert len(calls) == 2
            if label == "disable-in-flight":
                await store.webhooks.delete(
                    h["id"]
                )  # Isolate the subsequent HTTP receipt suite.
        print(
            f"released {label}: {saved['state']}, {len(calls)} mock upstream requests, {saved['attempts']} attempt"
        )


async def http_receipts(root, store, db):
    import base64, hashlib, hmac, time
    import httpx
    from fastapi import FastAPI
    from releasetracker.routers.webhooks import router, get_storage

    app = FastAPI()
    app.include_router(router)
    app.dependency_overrides[get_storage] = lambda: store
    dest = root / "http"
    dest.mkdir()
    cases = []
    hooks = []
    secret = "synthetic-http-oracle-key"
    for provider, mode in [
        ("github", "hmac"),
        ("forgejo", "hmac"),
        ("gitea", "hmac"),
        ("gitlab", "gitlab_token"),
        ("gitlab", "gitlab_signing"),
    ]:
        gitlab = provider == "gitlab"
        kind = "gitea" if provider == "forgejo" else provider
        t = await store.create_aggregate_tracker(
            AggregateTracker(
                name=f"{provider}-{mode}",
                sources=[
                    TrackerSource(
                        source_key="git",
                        source_type=kind,
                        source_config={"project": "group/demo"}
                        if gitlab
                        else {"repo": "group/demo"},
                    ),
                    TrackerSource(
                        source_key="image",
                        source_type="container",
                        source_config={
                            "registry": "registry.invalid",
                            "image": "nginx",
                        },
                    ),
                ],
            )
        )
        key = (
            "whsec_" + base64.b64encode(secret.encode()).decode()
            if mode == "gitlab_signing"
            else secret
        )
        hook = await store.webhooks.save(
            RepositoryWebhookInput(
                tracker_source_id=t.sources[0].id,
                provider=provider,
                enabled=True,
                auth_mode=mode,
                secret=key,
                linked_source_ids=[t.sources[1].id],
                branches=["main", "stable/[0-9]*"],
            )
        )
        hooks.append((provider, mode, hook["id"]))
    await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
    shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://isolated"
    ) as client:
        for provider, mode, hook in hooks:

            async def send(
                label, obj, event="release", key="release", bad=False, stale=False
            ):
                b = (
                    json.dumps(obj, ensure_ascii=False)
                    if not isinstance(obj, str)
                    else obj
                )
                body = b.encode()
                name = "gitea" if provider == "forgejo" else provider
                headers = {
                    "x-" + name + "-event": event,
                    "x-" + name + "-delivery": key,
                }
                digest = hmac.new(secret.encode(), body, "sha256").hexdigest()
                if mode == "gitlab_token":
                    headers.update(
                        {"x-gitlab-token": secret, "x-gitlab-event-uuid": key}
                    )
                elif mode == "gitlab_signing":
                    ts = str(int(time.time()) - (600 if stale else 0))
                    sig = base64.b64encode(
                        hmac.digest(
                            secret.encode(),
                            key.encode() + b"." + ts.encode() + b"." + body,
                            "sha256",
                        )
                    ).decode()
                    headers.update(
                        {
                            "webhook-timestamp": ts,
                            "webhook-id": key,
                            "webhook-signature": "v1," + sig,
                        }
                    )
                elif provider == "github":
                    headers["x-hub-signature-256"] = "sha256=" + digest
                else:
                    headers["x-" + name + "-signature"] = digest
                if bad:
                    body += b"!"
                    b = body.decode()
                    headers["x-gitlab-token"] = "wrong"
                url = "/api/webhooks/repository/" + hook
                r = await client.post(url, content=body, headers=headers)
                cases.append(
                    dict(
                        label=provider + "-" + mode + "-" + label,
                        url=url,
                        headers=headers,
                        body=b,
                        status=r.status_code,
                        response=r.json(),
                        retry=r.headers.get("retry-after", ""),
                    )
                )
                return r.status_code

            gl = provider == "gitlab"
            repo = (
                {"web_url": "https://gitlab.com/group/demo"}
                if gl
                else {
                    "html_url": (
                        "https://github.com"
                        if provider == "github"
                        else "https://gitea.com"
                    )
                    + "/group/demo"
                }
            )
            rel = (
                {"project": repo, "tag": "v1", "action": "create"}
                if gl
                else {
                    "action": "published",
                    "repository": repo,
                    "release": {"tag_name": "v1"},
                }
            )
            event = "Release Hook" if gl else "release"
            assert await send("accepted", rel, event) == 202
            assert await send("repeat", rel, event) == 200
            assert await send("body-repeat", rel, event, "another") == 200
            assert await send("conflict", rel | {"note": "changed"}, event) == 409
            assert await send("bad-signature", rel, event, bad=True) == 401
            assert await send("invalid-json", "{", event) == 400
            assert (
                await send("wrong-repo", rel | {"project": {}, "repository": {}}, event)
                == 403
            )
            if gl:
                w = {
                    "project": repo,
                    "object_attributes": {
                        "status": "success",
                        "tag": False,
                        "ref": "stable/2",
                        "id": 17,
                    },
                }
                ev = "Pipeline Hook"
            elif provider == "github":
                w = {
                    "action": "completed",
                    "repository": repo,
                    "workflow_run": {
                        "status": "completed",
                        "conclusion": "success",
                        "head_branch": "stable/2",
                        "id": 17,
                    },
                }
                ev = "workflow_run"
            else:
                w = {
                    "action": "success",
                    "run": {
                        "repository": repo,
                        "id": 17,
                        "ref": "stable/2",
                        "event_payload": json.dumps(
                            {"ref_type": "branch", "ref": "stable/2"}
                        ),
                    },
                }
                ev = "action_run_success"
            assert await send("linked-workflow", w, ev, "workflow") == 202
            if mode == "gitlab_signing":
                assert await send("expired", rel, event, "old", stale=True) == 401
    rows = [
        dict(r)
        for r in await (
            await db.execute(
                "SELECT delivery_id,tracker_source_id,webhook_generation,source_identity FROM source_refresh_requests ORDER BY id"
            )
        ).fetchall()
    ]
    (dest / "cases.json").write_text(json.dumps(dict(cases=cases, requests=rows)))
    print(
        f"{len(cases)} released HTTP responses and {len(rows)} source refresh requests"
    )


async def run():
    root = Path("/replay")
    path = database_path()
    assert not path.exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(path), keys)
    try:
        await store.initialize()
        await store.create_credential(
            Credential(name="pair-proof", type="github", token="synthetic-pair-proof")
        )
        t = await store.create_aggregate_tracker(
            AggregateTracker(
                name="多源",
                description="before",
                sources=[
                    TrackerSource(
                        source_key="upstream",
                        source_type="github",
                        credential_name="pair-proof",
                        source_config={"repo": "org/demo"},
                        release_channels=[
                            ReleaseChannel(
                                release_channel_key="stable",
                                name="stable",
                                type="release",
                            )
                        ],
                    ),
                    TrackerSource(
                        source_key="image",
                        source_type="container",
                        source_config={
                            "image": "nginx",
                            "registry": "registry.invalid",
                        },
                    ),
                    TrackerSource(
                        source_key="off",
                        source_type="gitea",
                        source_config={"repo": "org/off"},
                        enabled=False,
                    ),
                ],
            )
        )
        ids = [s.id for s in t.sources]
        db = await store._get_connection()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        await fetch_outcomes(root, db, keys)
        service = FetchTasks(store, None)
        steps = []

        async def submit(label, mode, source_ids=None, **args):
            try:
                r = await service.enqueue(
                    t.name, trigger_mode=mode, source_ids=source_ids, **args
                )
            except ValueError as e:
                steps.append(
                    dict(
                        label=label,
                        mode=mode,
                        sources=source_ids,
                        args=args,
                        error=str(e),
                    )
                )
                return None
            row = await (
                await db.execute(
                    "SELECT id,payload,resource_key,dedupe_key,attempts,max_retries FROM tasks WHERE id=?",
                    (r["task_id"],),
                )
            ).fetchone()
            steps.append(
                dict(
                    label=label,
                    mode=mode,
                    sources=source_ids,
                    args=args,
                    task=dict(row),
                )
            )
            return r["task_id"]

        first = await submit("manual-all", "manual")
        assert await submit("manual-repeat", "manual") == first
        scheduled = await submit("scheduled-all", "scheduled")
        assert scheduled != first
        claimed = await store.tasks.claim("fetch")
        assert claimed["id"] == first
        assert await submit("manual-running", "manual") == first
        partial = await submit("manual-subset", "manual", [ids[1], ids[1]])
        assert partial != first
        args = dict(
            request_ids=[8, 4],
            priority_aliases=["latest", "1.0"],
            trigger_key="webhook-requests:8,4",
            initial_attempts=1,
            max_retries=3,
        )
        hook = await submit("webhook-subset", "webhook", [ids[1]], **args)
        assert (
            hook != partial
            and await submit("webhook-repeat", "webhook", [ids[1]], **args) == hook
        )
        for name, selected in [
            ("disabled", [ids[2]]),
            ("missing", [999]),
            ("empty", []),
        ]:
            assert await submit(name, "manual", selected) is None
        assert await service.context(await store.tasks.get(partial)) is not None
        await db.execute(
            "UPDATE aggregate_trackers SET description='after' WHERE id=?", (t.id,)
        )
        await db.commit()
        assert await service.context(await store.tasks.get(partial)) is None
        assert await submit("after-edit", "manual", [ids[1]]) != partial
        count = (
            await (await db.execute("SELECT count(*) FROM task_triggers")).fetchone()
        )[0]
        (root / "steps.json").write_text(json.dumps(dict(steps=steps, triggers=count)))
        print(
            f"{len(steps)} released fetch ingress cases; {count} triggers; drift supersedes the old context"
        )
        # A real persisted delivery, including its linked container source, then ordinary admin edits.
        pair = await store.create_aggregate_tracker(
            AggregateTracker(
                name="hook-check",
                sources=[
                    TrackerSource(
                        source_key="repo",
                        source_type="github",
                        source_config={"repo": "org/check"},
                    ),
                    TrackerSource(
                        source_key="image",
                        source_type="container",
                        source_config={
                            "registry": "registry.invalid",
                            "image": "nginx",
                        },
                    ),
                ],
            )
        )
        repo, image = pair.sources
        data = RepositoryWebhookInput(
            tracker_source_id=repo.id,
            provider="github",
            enabled=True,
            secret="synthetic-receipt-proof",
            linked_source_ids=[image.id],
        )
        hook = await store.webhooks.save(data)
        event = RepositoryEvent(
            kind="workflow",
            action="success",
            ref="refs/tags/v1.2.3",
            repository={"full_name": "org/check"},
        )
        await store.webhooks.receive(
            hook, "fixture-workflow", "fixture-body", event, "", now=1
        )
        scheduler = RepositoryWebhookScheduler(store, None, None)
        scheduler.fetch_tasks = FetchTasks(
            store, SimpleNamespace(_manual_checks_in_progress=set())
        )
        dispatch = root / "dispatch"
        dispatch.mkdir()
        await db.execute("VACUUM INTO ?", (str(dispatch / "releases.db"),))
        shutil.copyfile(system_secrets_path(), dispatch / "system-secrets.json")
        await scheduler.tick()
        task = await store.tasks.claim("fetch")
        assert (
            task["payload"]["tracker_name"] == "hook-check"
            and len(task["payload"]["request_ids"]) == 2
        )
        row = await (
            await db.execute(
                "SELECT id,payload,dedupe_key FROM tasks WHERE id=?", (task["id"],)
            )
        ).fetchone()
        (dispatch / "expected.json").write_text(json.dumps(dict(row)))

        async def snapshot(label, expected):
            receipts = await scheduler.fetch_tasks.requests(task)
            assert len(receipts) == (0 if label == "hook-deleted" else 2)
            persisted = await store.tasks.get(task["id"])
            assert persisted["state"] == "running" and persisted["attempts"] == 0
            decision = await scheduler.fetch_tasks.prepare(task)
            assert (decision.code if decision else None) == expected
            dest = root / label
            dest.mkdir()
            await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
            shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
            print(f"released {label}: {expected or 'eligible'}")

        await snapshot("hook-active", None)
        await store.webhooks.save(
            data.model_copy(update={"enabled": False}), hook["id"]
        )
        await snapshot("hook-disabled", "configuration_changed")
        await store.webhooks.delete(hook["id"])
        await snapshot("hook-deleted", None)
        multi = await store.create_aggregate_tracker(
            AggregateTracker(
                name="two-hooks",
                sources=[
                    TrackerSource(
                        source_key=k,
                        source_type="github",
                        source_config={"repo": f"org/{k}"},
                    )
                    for k in ("a", "b")
                ],
            )
        )
        hs = []
        for s in multi.sources:
            h = await store.webhooks.save(
                RepositoryWebhookInput(
                    tracker_source_id=s.id,
                    provider="github",
                    enabled=True,
                    secret="synthetic-independent",
                )
            )
            hs.append(h)
            await store.webhooks.receive(
                h,
                "released-" + s.source_key,
                "body-" + s.source_key,
                RepositoryEvent(
                    kind="release",
                    action="published",
                    repository={"full_name": "org/" + s.source_key},
                ),
                "",
                now=1,
            )
        await scheduler.tick()
        combined = await store.tasks.claim("fetch")
        assert combined["payload"]["tracker_name"] == "two-hooks" and combined[
            "payload"
        ]["source_ids"] == sorted(s.id for s in multi.sources)
        both = root / "pair-active"
        both.mkdir()
        await db.execute("VACUUM INTO ?", (str(both / "releases.db"),))
        shutil.copyfile(system_secrets_path(), both / "system-secrets.json")
        await store.webhooks.save(
            RepositoryWebhookInput(
                tracker_source_id=multi.sources[0].id,
                provider="github",
                enabled=False,
                secret="synthetic-independent",
            ),
            hs[0]["id"],
        )
        assert (
            await scheduler.fetch_tasks.prepare(combined)
        ).code == "configuration_changed"
        dest = root / "pair-disabled"
        dest.mkdir()
        await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
        shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
        await store.webhooks.delete(hs[0]["id"])
        remaining = await scheduler.fetch_tasks.requests(combined)
        assert [r["tracker_source_id"] for r in remaining] == [
            multi.sources[1].id
        ] and await scheduler.fetch_tasks.prepare(combined) is None
        dest = root / "pair-deleted"
        dest.mkdir()
        await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
        shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
        print(
            "released two-hook fetch: A deleted, B receipt survives, A+B payload remains eligible"
        )
        await store.webhooks.delete(hs[1]["id"])
        await started_fetch(root, store, db)
        await http_receipts(root, store, db)
    finally:
        await store.close()


asyncio.run(run())
