"""Replay released legacy binding resolution on a synthetic, network-isolated database."""

import asyncio
import json
import secrets
import shutil
from contextlib import asynccontextmanager
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient
from releasetracker.config import ExecutorConfig
from releasetracker.executor_scheduler import ExecutorScheduler
from releasetracker.executor_trigger import enqueue_executor_binding_targets
from releasetracker.models import AggregateTracker, LoginRequest, Release, TrackerSource
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers.executors import router
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_targets import resolve_deployment_targets
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage import sqlite_selection
from releasetracker.storage.sqlite import SQLiteStorage


@asynccontextmanager
async def api_client(store, keys):
    app = FastAPI()
    app.include_router(router)
    app.state.storage = store
    app.state.system_key_manager = keys
    app.state.executor_scheduler = SimpleNamespace(
        deploy_tasks=DeployTasks(store, None), refresh_executor=AsyncMock()
    )
    auth = AuthService(store, keys)
    await auth.ensure_admin_user()
    admin = await store.get_user_by_username("admin")
    password = secrets.token_urlsafe(32)
    await store.update_user_password(admin.id, pwd_context.hash(password))
    _, pair = await auth.login(LoginRequest(username="admin", password=password))
    async with AsyncClient(
        transport=ASGITransport(app=app), base_url="http://isolated.test"
    ) as client:
        yield client, {"Authorization": "Bearer " + pair.access_token}


async def run_manual(store, keys, eid):
    async with api_client(store, keys) as (client, headers):
        path = f"/api/executors/{eid}/run"
        denied = await client.post(path)
        assert denied.status_code == 401, denied.status_code
        response = await client.post(path, headers=headers)
        assert response.status_code == 202, response.status_code
        return response.json()


async def run():
    replay = Path("/replay")
    shutil.copyfile(replay / "0.db", database_path())
    shutil.copyfile(replay / "system-secrets.json", system_secrets_path())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        db = await store._get_connection()
        await db.execute(
            """INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(90,71,'never-seen','container','{"registry":"registry.invalid","image":"never-seen"}','2026-01-01','2026-01-01')"""
        )
        await db.execute(
            """INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) SELECT 91,aggregate_tracker_id,'never-seen-stable',source_type,json_set(source_config,'$.release_channels',json('[{"release_channel_key":"explicit-stable","name":"stable","enabled":true}]')),created_at,updated_at FROM aggregate_tracker_sources WHERE id=90"""
        )
        # Freeze an enabled test connection in the task identity; the oracle never contacts it.
        await db.execute("UPDATE runtime_connections SET enabled=1 WHERE id=1")
        await db.commit()
        results = []
        for name, source, channel in [
            ("unbound", None, "stable"),
            ("unobserved", 90, "stable"),
            ("unobserved-stable", 91, "stable"),
            ("no-channel", None, None),
            ("explicit", 11, "stable"),
        ]:
            eid = await store.save_executor_config(
                ExecutorConfig(
                    name=name,
                    runtime_type="docker",
                    runtime_connection_id=1,
                    tracker_name="scope",
                    tracker_source_id=source,
                    channel_name=channel,
                    update_mode="immediate",
                    target_ref={"mode": "container", "container_name": "nginx"},
                )
            )
            ex = await store.get_executor_config(eid)
            assert ex is not None and ex.tracker_source_id == source
            manual = await resolve_deployment_targets(store, ex, manual=True)
            changed = await enqueue_executor_binding_targets(
                store, ex, tracker_name="scope"
            )
            desired = await store.get_executor_desired_state(eid)
            queued = None
            if changed:
                request = await DeployTasks(store, None).enqueue(
                    eid, manual=False, desired_revision=desired.desired_state_revision
                )
                task = await store.tasks.get(request["task_id"])
                assert task["state"] == "queued"
                queued = task["payload"]["targets"]
                assert queued == manual
            manual_request = None
            if name == "no-channel":
                request = await run_manual(store, keys, eid)
                task = await store.tasks.get(request["task_id"])
                assert task["state"] == "queued"
                manual_eid = eid
                manual_request = task["payload"]["targets"]
                assert manual_request == manual
            results.append(
                dict(
                    name=name,
                    source=source,
                    channel=channel,
                    manual=manual,
                    queued=queued,
                    manual_request=manual_request,
                )
            )
        by_name = {r["name"]: r for r in results}
        image_a = ["1.0", f"sha256:{149:064x}"]
        image_b = ["1.0", f"sha256:{159:064x}"]
        assert (
            by_name["unbound"]["manual"][0]["target"] is None
            and by_name["unobserved"]["queued"] is None
        )
        assert (
            by_name["unobserved-stable"]["queued"][0]["source_id"] == 91
            and by_name["unobserved-stable"]["queued"][0]["target"] == image_a
        )
        assert (
            by_name["no-channel"]["manual_request"][0]["target"] == image_a
            and by_name["no-channel"]["queued"] is None
        )
        assert by_name["explicit"]["queued"][0]["target"] == image_b
        assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        for phase in ("conflict", "single", "shared"):
            if phase == "single":
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET enabled=0 WHERE id IN (11,12)"
                )
                await db.commit()
            if phase == "shared":
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET enabled=1 WHERE id IN (11,12)"
                )
                tracker = await store.get_aggregate_tracker("scope")
                release = Release(
                    tracker_name="scope",
                    tracker_type="container",
                    name="1.0",
                    version="1.0",
                    tag_name="1.0",
                    url="",
                    commit_sha=image_a[1],
                    artifact_digest=image_a[1],
                )
                for source in tracker.sources:
                    if source.id in (11, 12):
                        await sqlite_selection.save_candidates(
                            store, source, [release], listed_tags=["1.0"]
                        )
                await sqlite_selection.refresh_selections(store, tracker)
            response = await run_manual(store, keys, manual_eid)
            task = await store.tasks.get(response["task_id"])
            assert task["payload"]["targets"][0]["target"] == image_a
            assert task["payload"]["targets"][0]["source_id"] is None
            out = database_path().parent / phase
            out.mkdir()
            shutil.copyfile(system_secrets_path(), out / "system-secrets.json")
            await db.commit()
            await db.execute("VACUUM INTO ?", (str(out / "releases.db"),))
            if phase == "conflict":
                await db.execute(
                    "UPDATE executors SET tracker_source_id=11,channel_name='stable' WHERE id=?",
                    (manual_eid,),
                )
                await db.commit()
                response = await run_manual(store, keys, manual_eid)
                rebound = await store.tasks.get(response["task_id"])
                assert rebound["payload"]["targets"][0]["target"] == image_b
                assert (
                    rebound["payload"]["config_identity"]
                    != task["payload"]["config_identity"]
                )
                (out / "rebound.json").write_text(json.dumps(rebound["payload"]))
                await db.execute(
                    "UPDATE executors SET tracker_source_id=NULL,channel_name=NULL WHERE id=?",
                    (manual_eid,),
                )
                await db.commit()
        git = await store.create_aggregate_tracker(
            AggregateTracker(
                name="git-only",
                sources=[
                    TrackerSource(
                        source_key="git",
                        source_type="github",
                        source_config={"repo": "offline/example"},
                    )
                ],
            )
        )
        version = "2.3.4"
        await sqlite_selection.save_candidates(
            store,
            git.sources[0],
            [
                Release(
                    tracker_name="git-only",
                    tracker_type="github",
                    name=version,
                    version=version,
                    tag_name=version,
                    url="",
                    commit_sha="a" * 40,
                )
            ],
        )
        await sqlite_selection.refresh_selections(store, git)
        # Exercise public save routes before directly inserting the deliberately invalid upgrade fixture.
        base = {
            "name": "binding-api-control",
            "runtime_type": "docker",
            "runtime_connection_id": 1,
            "tracker_name": "git-only",
            "channel_name": "stable",
            "update_mode": "manual",
            "target_ref": {"mode": "container", "container_name": "isolated"},
        }
        async with api_client(store, keys) as (client, headers):
            for src, detail in [
                (None, "tracker_source_id must be specified"),
                (
                    git.sources[0].id,
                    "Runtime executors must be bound to a deployable image source",
                ),
            ]:
                response = await client.post(
                    "/api/executors",
                    headers=headers,
                    json=base | ({"tracker_source_id": src} if src is not None else {}),
                )
                assert (response.status_code, response.json().get("detail")) == (
                    400,
                    detail,
                ), response.text
                assert await store.get_executor_config_by_name(base["name"]) is None
            response = await client.post(
                "/api/executors",
                headers=headers,
                json=base | {"tracker_name": "scope", "tracker_source_id": 91},
            )
            assert response.status_code == 200, response.text
            saved = response.json()["id"]
            response = await client.put(
                f"/api/executors/{saved}",
                headers=headers,
                json=base | {"tracker_source_id": git.sources[0].id},
            )
            assert (response.status_code, response.json().get("detail")) == (
                400,
                "Runtime executors must be bound to a deployable image source",
            ), response.text
            assert (await store.get_executor_config(saved)).tracker_source_id == 91
        # This bypasses the product API. It is not a valid executor binding produced by normal setup.
        ex = await store.save_executor_config(
            ExecutorConfig(
                name="git-only",
                runtime_type="docker",
                runtime_connection_id=1,
                tracker_name="git-only",
                channel_name=None,
                update_mode="manual",
                target_ref={"mode": "container", "container_name": "isolated"},
            )
        )
        req = await run_manual(store, keys, ex)
        task = await store.tasks.get(req["task_id"])
        assert task["state"] == "queued"
        assert task["payload"]["targets"][0]["target"] == [version, None]
        # Exercise the released pre-adapter guard, not a real engine or a claimed task.
        await db.execute("UPDATE runtime_connections SET enabled=1 WHERE id=1")
        await db.commit()
        scheduler = ExecutorScheduler(store)

        def no_adapter(*args, **kwargs):
            raise AssertionError("an unbound executor must not reach its runtime")

        scheduler._get_adapter = no_adapter
        for eid in (ex, manual_eid):
            config = await store.get_executor_config(eid)
            outcome = await scheduler._execute_executor(config, manual=True)
            assert (outcome.status, outcome.message) == (
                "failed",
                "tracker source binding missing",
            ), outcome
        results.append(
            {"name": "git-only", "manual_request": task["payload"]["targets"]}
        )
        out = database_path().parent / "git-only"
        out.mkdir()
        shutil.copyfile(system_secrets_path(), out / "system-secrets.json")
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(out / "releases.db"),))
        print(json.dumps(results, indent=2, sort_keys=True))
    finally:
        await store.close()


asyncio.run(run())
