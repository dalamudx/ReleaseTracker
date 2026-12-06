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
        from releasetracker.config import ExecutorConfig

        await db.execute(
            "INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(1,1,'fixture','container','{}','2026-01-01','2026-01-01')"
        )
        import asyncssh

        ssh_credential = await store.create_credential(
            Credential(
                name="list-ssh",
                type="ssh",
                secrets={
                    "auth_method": "private_key",
                    "private_key": asyncssh.generate_private_key("ssh-ed25519")
                    .export_private_key()
                    .decode(),
                },
            )
        )
        portainer_credential = await store.create_credential(
            Credential(
                name="list-portainer",
                type="portainer_runtime",
                token="private-list-sentinel",
            )
        )
        for cid, kind, config, credential in [
            (2, "podman", {"socket": "unix:///not-mounted/podman.sock"}, None),
            (3, "kubernetes", {"in_cluster": True}, None),
            (
                4,
                "portainer",
                {"base_url": "https://portainer.invalid", "endpoint_id": 1},
                portainer_credential,
            ),
            (5, "ssh", {"host": "ssh.invalid", "username": "fixture"}, ssh_credential),
        ]:
            await db.execute(
                "INSERT INTO runtime_connections(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(?,?,?,0,?,?,'2026-01-01','2026-01-01')",
                (cid, f"list-{kind}", kind, json.dumps(config), credential),
            )
        await db.commit()
        for name, kind, cid, ref in [
            ("compose", "docker", 1, {"mode": "docker_compose", "project": "fixture"}),
            (
                "podman",
                "podman",
                2,
                {
                    "mode": "container",
                    "container_id": "fixture",
                    "container_name": "fixture",
                },
            ),
            (
                "workload",
                "kubernetes",
                3,
                {
                    "mode": "kubernetes_workload",
                    "namespace": "fixture",
                    "kind": "Deployment",
                    "name": "fixture",
                },
            ),
            (
                "helm",
                "kubernetes",
                3,
                {
                    "mode": "helm_release",
                    "namespace": "fixture",
                    "release_name": "fixture",
                },
            ),
            (
                "stack",
                "portainer",
                4,
                {
                    "mode": "portainer_stack",
                    "endpoint_id": 1,
                    "stack_id": 1,
                    "stack_name": "fixture",
                    "stack_type": "standalone",
                },
            ),
            (
                "ssh",
                "ssh",
                5,
                {
                    "mode": "ssh_compose",
                    "project": "fixture",
                    "working_dir": "/fixture",
                    "config_files": ["compose.yaml"],
                    "tool": "docker_compose",
                },
            ),
        ]:
            grouped = ref["mode"] in {
                "docker_compose",
                "kubernetes_workload",
                "portainer_stack",
                "ssh_compose",
            }
            await store.create_executor_config(
                ExecutorConfig(
                    name=name,
                    runtime_type=kind,
                    runtime_connection_id=cid,
                    tracker_name="fixture",
                    target_ref=ref,
                    enabled=False,
                    update_mode="maintenance_window",
                    maintenance_window={"start_time": "23:00", "end_time": "02:00"},
                    description="中文 Read-only",
                    service_bindings=[
                        {
                            "service": "api",
                            "tracker_source_id": 1,
                            "channel_name": "stable",
                        }
                    ]
                    if grouped
                    else [],
                    health_check={"use_default_strategy": kind != "ssh"},
                )
            )
        await db.execute(
            "UPDATE executors SET target_ref=json_set(target_ref,'$.ignored','private-list-sentinel'), maintenance_window=json_set(maintenance_window,'$.ignored','private-list-sentinel') WHERE id=1"
        )
        await db.execute(
            "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,update_mode,enabled,target_ref,created_at,updated_at) VALUES(9,'invalid-mode','docker',1,'fixture','manual',1,'{\"mode\":\"unknown\"}','2026-01-01','2026-01-01')"
        )
        for offset, (kind, cid, mode) in enumerate(
            [
                ("docker", 1, None),
                ("docker", 1, "kubernetes_workload"),
                ("docker", 1, "helm_release"),
                ("docker", 1, "portainer_stack"),
                ("docker", 1, "ssh_compose"),
                ("kubernetes", 3, "container"),
                ("kubernetes", 3, "docker_compose"),
                ("portainer", 4, "container"),
                ("ssh", 5, "container"),
                ("docker", 1, ""),
            ]
        ):
            await db.execute(
                "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,update_mode,enabled,target_ref,created_at,updated_at) VALUES(?,?,?,?,'fixture','manual',1,?,'2026-01-01','2026-01-01')",
                (
                    10 + offset,
                    f"invalid-{offset}",
                    kind,
                    cid,
                    json.dumps({"mode": mode} if mode is not None else {}),
                ),
            )
        await db.execute(
            "INSERT INTO executor_status(executor_id,last_run_at,last_result,last_error,last_version,updated_at) VALUES(1,'2026-01-01T12:00:00.123456+08:00','failed','fixture error','v1.0','2026-01-01T12:00:00.123456+08:00')"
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
        from releasetracker.routers import runtime_connections, settings
        app.include_router(runtime_connections.router)
        app.include_router(settings.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://fixture",
            headers={"Authorization": "Bearer " + token.access_token},
        ) as client:
            for name, path in [("connections", "/api/runtime-connections?skip=0&limit=1000"), ("settings", "/api/settings")]:
                response = await client.get(path)
                assert response.status_code == 200 and "private-list-sentinel" not in response.text
                (root / f"executor-picker-{name}.json").write_text(response.text)
            listing = []
            for query in [
                "",
                "?skip=2&limit=3",
                "?skip=99",
                "?limit=0",
                "?skip=-1&limit=-1",
                "?search=READ-ONLY",
                "?search=中文",
                "?search=list-kubernetes",
                "?search=podman",
                "?search= fixture ",
                "?search=%25",
                "?search=missing",
                "?limit=1&limit=2",
                "?limit=1.0",
                "?skip=bad&limit=bad",
                "?limit=",
            ]:
                response = await client.get("/api/executors" + query)
                listing.append(
                    dict(
                        url=str(response.request.url.raw_path, "utf-8"),
                        code=response.status_code,
                        body=response.json(),
                        auth=True,
                    )
                )
            request = client.build_request("GET", "/api/executors")
            del request.headers["Authorization"]
            response = await client.send(request)
            listing.append(
                dict(
                    url="/api/executors",
                    code=response.status_code,
                    body=response.json(),
                    auth=False,
                )
            )
            assert listing[0]["code"] == 200 and listing[0]["body"]["total"] == 19
            assert "private-list-sentinel" not in json.dumps(listing)
            (root / "executor-list.json").write_text(json.dumps(listing))
            details = []
            for executor_id in [*range(1, 20), 999, -1, "x", "1.0"]:
                response = await client.get(f"/api/executors/{executor_id}")
                details.append(
                    dict(
                        url=str(response.request.url.raw_path, "utf-8"),
                        code=response.status_code,
                        body=response.json(),
                        auth=True,
                    )
                )
            request = client.build_request("GET", "/api/executors/1")
            del request.headers["Authorization"]
            response = await client.send(request)
            details.append(
                dict(
                    url="/api/executors/1",
                    code=response.status_code,
                    body=response.json(),
                    auth=False,
                )
            )
            assert len(details) == 24 and details[0]["body"]["latest_run"]["id"] == 24
            assert "private-list-sentinel" not in json.dumps(details)
            (root / "executor-detail.json").write_text(json.dumps(details))
            from unittest.mock import patch
            configs = []
            # No network: all runtime reads fail. Only the released router decides what to return.
            with patch.object(executors, "_get_runtime_adapter", side_effect=ValueError("private-list-sentinel")):
                for executor_id in [*range(1, 20), 999, -1, "x", "1.0"]:
                    response = await client.get(f"/api/executors/{executor_id}/config")
                    configs.append(dict(url=response.request.url.path, code=response.status_code, body=response.json(), auth=True))
                request = client.build_request("GET", "/api/executors/1/config")
                del request.headers["Authorization"]
                response = await client.send(request)
                configs.append(dict(url=request.url.path, code=response.status_code, body=response.json(), auth=False))
            assert configs[0]["body"]["current_images"] == {} and configs[-1]["code"] == 401
            assert "private-list-sentinel" not in json.dumps(configs)
            (root / "executor-config.json").write_text(json.dumps(configs))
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
