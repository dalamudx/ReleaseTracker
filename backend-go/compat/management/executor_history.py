"""Read released executor history on a disposable database; never start a worker."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import executors
from releasetracker.services.auth import AuthService, pwd_context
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
        await store.create_credential(
            Credential(
                name="fixture-proof", type="github", token="synthetic-pair-proof"
            )
        )
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(password))
        _, token = await auth.login(LoginRequest(username="admin", password=password))
        (root / "access").write_text(token.access_token)
        db = await store._get_connection()
        await db.execute(
            "INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'unused','docker',1,'{\"socket\":\"unix:///not-mounted/docker.sock\"}','2026-01-01','2026-01-01')"
        )
        await db.execute(
            "INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'fixture','2026-01-01','2026-01-01')"
        )
        # History fixtures do not imply a deployable source or authorize a task.
        for id in [1, 2]:
            await db.execute(
                "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(?,?,'docker',1,'fixture',1,'immediate','{\"mode\":\"container\",\"container_name\":\"unused\"}','2026-01-01','2026-01-01')",
                (id, f"history-{id}"),
            )
        statuses = [
            "queued",
            "running",
            "health_checking",
            "success",
            "failed",
            "skipped",
        ]
        for index in range(25):
            stamp = (
                "2026-01-01T12:00:00.123456+08:00"
                if index < 23
                else "2026-01-01T13:00:00"
            )
            await db.execute(
                "INSERT INTO executor_run_history(executor_id,started_at,finished_at,status,from_version,to_version,message,diagnostics,created_at) VALUES(?,?,?,?,?,?,?,?,?)",
                (
                    1 if index < 24 else 2,
                    stamp,
                    stamp if index % 2 else None,
                    statuses[index % 6],
                    "v1.0" if index % 2 else None,
                    f"v{index}.0",
                    "中文 Needle" if index % 3 else "a_b",
                    [
                        None,
                        "null",
                        "{}",
                        "{broken",
                        '{"message":"fixture","count":9007199254740993}',
                    ][index % 5],
                    stamp,
                ),
            )
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        app = FastAPI()
        app.include_router(executors.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://fixture",
            headers={"Authorization": "Bearer " + token.access_token},
        ) as client:
            paths = [
                "/api/executors/1/history" + query
                for query in [
                    "",
                    "?skip=20&limit=3",
                    "?skip=30",
                    "?limit=0",
                    "?limit=-1&skip=-2",
                    "?status=success",
                    "?status=unknown",
                    "?search=needle",
                    "?search=中文",
                    "?search=v1",
                    "?search=a_b",
                    "?search=%25",
                    "?status=failed&search=needle&limit=1",
                    "?limit=2&limit=3",
                    "?limit=1.0",
                    "?skip=bad",
                    "?limit=",
                    "?skip=bad&limit=bad",
                ]
            ]
            paths.extend(
                [
                    "/api/executors/2/history",
                    "/api/executors/999/history",
                    "/api/executors/-1/history",
                    "/api/executors/bad/history",
                    "/api/executors/1.0/history",
                ]
            )
            for path in paths:
                response = await client.get(path)
                cases.append(
                    dict(
                        url=path,
                        code=response.status_code,
                        body=response.json(),
                        auth=True,
                    )
                )
            request = client.build_request("GET", "/api/executors/1/history")
            del request.headers["Authorization"]
            response = await client.send(request)
            cases.append(
                dict(
                    url=str(request.url.raw_path, "utf-8"),
                    code=response.status_code,
                    body=response.json(),
                    auth=False,
                )
            )
            writes = []
            for path, mode in [
                ("/api/executors/1/history", "unauthenticated"),
                ("/api/executors/1/history", "no-csrf"),
                ("/api/executors/999/history", "bearer"),
                ("/api/executors/bad/history", "bearer"),
                ("/api/executors/1/history", "bearer"),
                ("/api/executors/1/history", "bearer"),
                ("/api/executors/1/history", "revoked"),
            ]:
                if mode == "revoked":
                    await db.execute("DELETE FROM sessions")
                    await db.commit()
                request = client.build_request("DELETE", path)
                if mode in {"unauthenticated", "no-csrf"}:
                    del request.headers["Authorization"]
                if mode == "no-csrf":
                    request.headers["Cookie"] = (
                        "releasetracker-access=" + token.access_token
                    )
                response = await client.send(request)
                rows = await (
                    await db.execute("SELECT id FROM executor_run_history ORDER BY id")
                ).fetchall()
                writes.append(
                    dict(
                        url=path,
                        mode=mode,
                        code=response.status_code,
                        body=response.json(),
                        remaining=[r[0] for r in rows],
                    )
                )
            assert [case["code"] for case in writes] == [
                401,
                403,
                404,
                422,
                200,
                200,
                401,
            ]
            assert (
                writes[4]["body"]["deleted"] == 11 and writes[5]["body"]["deleted"] == 0
            )
            (root / "executor-history-clear.json").write_text(json.dumps(writes))
        assert (
            cases[0]["code"] == 200
            and cases[0]["body"]["total"] == 24
            and len(cases[0]["body"]["items"]) == 20
        )
        (root / "executor-history.json").write_text(json.dumps(cases))
        print(
            f"{len(cases)} released executor-history HTTP responses; no runtime requests"
        )
    finally:
        await store.close()


asyncio.run(main())
