"""Replay released legacy binding resolution on a synthetic, network-isolated database."""

import asyncio
import json
import shutil
from pathlib import Path

import secrets
from types import SimpleNamespace

from fastapi import FastAPI
from httpx import ASGITransport, AsyncClient
from releasetracker.models import LoginRequest
from releasetracker.routers.executors import router
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.config import ExecutorConfig
from releasetracker.executor_trigger import enqueue_executor_binding_targets
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_targets import resolve_deployment_targets
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def run_manual(store, keys, eid):
    app = FastAPI()
    app.include_router(router)
    app.state.storage = store
    app.state.system_key_manager = keys
    app.state.executor_scheduler = SimpleNamespace(
        deploy_tasks=DeployTasks(store, None)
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
        path = f"/api/executors/{eid}/run"
        denied = await client.post(path)
        assert denied.status_code == 401, denied.status_code
        response = await client.post(
            path, headers={"Authorization": "Bearer " + pair.access_token}
        )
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
        print(json.dumps(results, indent=2, sort_keys=True))
    finally:
        await store.close()


asyncio.run(run())
