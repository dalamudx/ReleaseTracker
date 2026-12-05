"""Check what a normal admin source removal does to a saved single-container binding. Never claim a deployment."""

import asyncio
import json
import secrets
import shutil
from pathlib import Path
import subprocess
from types import SimpleNamespace
from unittest.mock import AsyncMock
import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest, Release
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers, executors, credentials
from releasetracker.scheduler import ReleaseScheduler
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage import sqlite_selection


async def main():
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
        await store.create_credential(
            Credential(
                name="fixture-proof", type="github", token="synthetic-pair-proof"
            )
        )
        db = await store._get_connection()
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(password))
        _, token = await auth.login(LoginRequest(username="admin", password=password))
        app = FastAPI()
        app.include_router(trackers.router)
        app.include_router(executors.router)
        app.include_router(credentials.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        app.state.scheduler = ReleaseScheduler(store)
        app.state.executor_scheduler = SimpleNamespace(
            deploy_tasks=DeployTasks(store, None), refresh_executor=AsyncMock()
        )
        await db.execute(
            "INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'unused','docker',1,'{\"socket\":\"unix:///not-mounted/docker.sock\"}','2026-01-01','2026-01-01')"
        )
        await db.commit()
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://fixture",
            headers={"Authorization": "Bearer " + token.access_token},
        ) as client:
            sources = [
                dict(
                    source_key=k,
                    source_rank=i,
                    source_type="container",
                    source_config=dict(registry="registry.invalid", image=img),
                    release_channels=[
                        dict(
                            name="stable", release_channel_key="stable", type="release"
                        )
                    ],
                )
                for i, (k, img) in enumerate([("a", "nginx"), ("b", "haproxy")])
            ]
            cfg = dict(
                name="removal",
                enabled=True,
                primary_changelog_source_key="a",
                sources=sources,
            )
            r = await client.post("/api/trackers", json=cfg)
            assert r.status_code == 200, (r.status_code, r.text)
            track = await store.get_aggregate_tracker("removal")
            a, b = track.sources
            ex = dict(
                name="bound-to-nginx",
                runtime_type="docker",
                runtime_connection_id=1,
                tracker_name="removal",
                tracker_source_id=a.id,
                channel_name="stable",
                update_mode="manual",
                target_ref=dict(mode="container", container_name="isolated"),
            )
            r = await client.post("/api/executors", json=ex)
            assert r.status_code == 200, (r.status_code, r.text)
            eid = r.json()["id"]
            # Publish only the remaining repository. The removed source has no audit or task dependencies.
            sha = "sha256:" + "b" * 64
            item = Release(
                tracker_name="removal",
                tracker_type="container",
                name="1.0",
                version="1.0",
                tag_name="1.0",
                url="https://registry.invalid/haproxy",
                artifact_digest=sha,
                commit_sha=sha,
            )
            run = await store.create_source_fetch_run(b.id, trigger_mode="manual")
            written = await store.append_source_history_for_run(
                run, b, [item], aggregate_tracker_id=track.id
            )
            await store.finalize_source_fetch_run(
                run, status="success", fetched_count=1, filtered_in_count=1
            )
            await store.upsert_tracker_release_history(
                track.id,
                item,
                primary_source_release_history_id=next(iter(written.values())),
                source_type="container",
            )
            await sqlite_selection.refresh_selections(store, track)
            root = Path("/replay")
            picker = await client.get("/api/credentials?limit=1000")
            assert picker.status_code == 200 and "synthetic-pair-proof" not in picker.text
            (root / "picker.json").write_text(picker.text)
            await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
            shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
            (root / "access").write_text(token.access_token)
            (root / "edit.json").write_text(
                json.dumps(
                    cfg | dict(primary_changelog_source_key="b", sources=[sources[1]])
                )
            )
            r = await client.put(
                "/api/trackers/removal",
                json=cfg | dict(primary_changelog_source_key="b", sources=[sources[1]]),
            )
            status = r.status_code
            state = dict(
                await (
                    await db.execute(
                        "SELECT enabled,tracker_source_id FROM executors WHERE id=?",
                        (eid,),
                    )
                ).fetchone()
            )
            r = await client.post(f"/api/executors/{eid}/run")
            assert (
                status == 200
                and state == {"enabled": 1, "tracker_source_id": None}
                and r.status_code == 202
            )
            task = await store.tasks.get(r.json()["task_id"])
            (target,) = task["payload"]["targets"]
            assert target["source_id"] is None and target["target"] == ["1.0", sha]
            count = (
                await (
                    await db.execute("SELECT count(*) FROM executor_run_history")
                ).fetchone()
            )[0]
            assert count == 0
            print(
                json.dumps(
                    dict(
                        update=status,
                        previous_binding=a.id,
                        remaining_source=b.id,
                        after=state,
                        run=r.status_code,
                        queued_target=target["target"],
                        run_records=count,
                    )
                )
            )
    finally:
        await store.close()


asyncio.run(main())
