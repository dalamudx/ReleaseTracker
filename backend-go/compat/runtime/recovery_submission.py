"""Compare reviewed and historical default rollback submissions on the released admin API. Never claim the resulting recovery tasks."""

import asyncio
import json
import secrets
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
import httpx
from fastapi import FastAPI
from releasetracker.config import ExecutorConfig, RuntimeConnectionConfig
from releasetracker.models import ExecutorSnapshot, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import executors
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.recovery_tasks import RecoveryTasks
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(password))
        _, token = await auth.login(LoginRequest(username="admin", password=password))
        conn = RuntimeConnectionConfig(
            name="fixture rollback",
            type="kubernetes",
            config={"namespace": "fixture", "in_cluster": True},
        )
        cid = await store.create_runtime_connection(conn)
        ref = {
            "mode": "kubernetes_workload",
            "name": "fixture",
            "namespace": "fixture",
            "kind": "Deployment",
        }
        eid = await store.create_executor_config(
            ExecutorConfig(
                name="fixture rollback",
                tracker_name="edge",
                runtime_type="kubernetes",
                runtime_connection_id=cid,
                target_ref=ref,
                service_bindings=[
                    {
                        "service": "web",
                        "tracker_source_id": 10,
                        "channel_name": "stable",
                    }
                ],
            )
        )
        adapter = KubernetesRuntimeAdapter(conn, apps_api=SimpleNamespace())
        sched = SimpleNamespace(snapshot_service=None)
        sched.recovery_tasks = RecoveryTasks(store, sched)
        app = FastAPI()
        app.include_router(executors.router)
        app.state.storage = store
        app.state.executor_scheduler = sched
        app.state.system_key_manager = keys

        def snap(char, replicas):
            image = "nginx@sha256:" + char * 64
            spec = {
                "replicas": replicas,
                "selector": {"matchLabels": {"app": "fixture"}},
                "template": {"spec": {"containers": [{"name": "web", "image": image}]}},
            }
            return {
                **ref,
                "runtime_type": "kubernetes",
                "recovery_scope": "workload_spec",
                "containers": {"web": image},
                "workload": {
                    "kind": "Deployment",
                    "metadata": {
                        "uid": "one",
                        "generation": 4,
                        "resourceVersion": "12",
                    },
                    "spec": spec,
                    "api_spec": spec,
                },
            }

        async def save(data):
            return await store.create_executor_snapshot(
                ExecutorSnapshot(
                    executor_id=eid, snapshot_data=data, trigger="pre_update"
                )
            )

        A = await save(snap("a", 1))
        live = snap("c", 3)
        path = f"/api/executors/{eid}/rollback"
        db = await store._get_connection()
        with (
            patch.object(executors, "_get_runtime_adapter", return_value=adapter),
            patch.object(
                adapter, "capture_snapshot", AsyncMock(side_effect=lambda *a, **k: live)
            ),
            patch(
                "releasetracker.services.recovery_diff.capture_current",
                AsyncMock(side_effect=lambda *a, **k: live),
            ),
        ):
            async with httpx.AsyncClient(
                transport=httpx.ASGITransport(app=app),
                base_url="http://fixture.invalid",
                headers={"Authorization": "Bearer " + token.access_token},
            ) as client:
                resp = await client.post(
                    path + "/preview", json={"snapshot_id": A, "include_diff": True}
                )
                assert resp.status_code == 200, resp.status_code
                preview = resp.json()
                assert preview["snapshot_valid"] and not preview["mutation_performed"]
                finger = preview["configuration_diff"]["review_fingerprint"]
                assert finger
                B = await save(snap("b", 2))
                unchanged = await client.post(
                    path + "/preview", json={"snapshot_id": A, "include_diff": True}
                )
                assert (
                    unchanged.status_code == 200
                    and unchanged.json()["configuration_diff"]["review_fingerprint"]
                    == finger
                )
                live = snap("c", 4)

                async def count():
                    return (
                        await (
                            await db.execute(
                                "SELECT count(*) FROM tasks WHERE kind='recover'"
                            )
                        ).fetchone()
                    )[0]

                before = await count()
                resp = await client.post(
                    path, json={"snapshot_id": A, "review_fingerprint": finger}
                )
                assert resp.status_code == 409 and await count() == before, (
                    resp.status_code,
                    resp.text,
                )
                for label, payload, expected in [
                    ("id-only", {"snapshot_id": A}, A),
                    ("no-body", None, B),
                ]:
                    resp = await client.post(
                        path, **({"json": payload} if payload is not None else {})
                    )
                    assert resp.status_code == 202, resp.status_code
                    tid = resp.json()["task_id"]
                    row = await (
                        await db.execute(
                            "SELECT payload,state,attempts FROM tasks WHERE id=? AND kind='recover'",
                            (tid,),
                        )
                    ).fetchone()
                    p = json.loads(row[0])
                    assert (
                        p["snapshot_id"] == expected
                        and p.get("review_fingerprint") is None
                        and row[1:] == ("queued", 0)
                    )
                    print(
                        label,
                        "202; selected",
                        "A" if expected == A else "B",
                        "; no recovery attempted",
                    )
                resp = await client.post(
                    path + "/preview", json={"snapshot_id": A, "include_diff": True}
                )
                current = resp.json()["configuration_diff"]["review_fingerprint"]
                assert current != finger
                resp = await client.post(
                    path, json={"snapshot_id": A, "review_fingerprint": current}
                )
                assert resp.status_code == 202
                print("stale review: 409, no task; refreshed review: 202")
                # Private inputs for the Go differential test; confined to this disposable directory.
                data = dict(
                    eid=eid,
                    a=A,
                    b=B,
                    token=token.access_token,
                    original=finger,
                    fresh=current,
                    task=resp.json()["task_id"],
                    current=snap("c", 4),
                    executor=(await store.get_executor_config(eid)).model_dump(
                        mode="json"
                    ),
                    connection=(await store.get_runtime_connection(cid)).model_dump(
                        mode="json"
                    ),
                )
                cases = []
                for label, suffix, body, fault, auth_mode in [
                    ("selected", str(eid), {"snapshot_id": A, "include_diff": True}, "", "bearer"),
                    ("no-diff", str(eid), {"snapshot_id": A}, "", "bearer"),
                    ("latest", str(eid), None, "", "bearer"),
                    ("null-id", str(eid), {"snapshot_id": None, "include_diff": True}, "", "bearer"),
                    ("unknown-field", str(eid), {"snapshot_id": A, "unused": 1}, "", "bearer"),
                    ("string-id", str(eid), {"snapshot_id": str(A), "include_diff": "true"}, "", "bearer"),
                    ("float-id", str(eid), {"snapshot_id": float(A), "include_diff": "off"}, "", "bearer"),
                    ("invalid-id", str(eid), {"snapshot_id": "x"}, "", "bearer"),
                    ("fractional-id", str(eid), {"snapshot_id": 1.5}, "", "bearer"),
                    ("invalid-bool", str(eid), {"snapshot_id": A, "include_diff": None}, "", "bearer"),
                    ("invalid-path", "x", {"snapshot_id": A}, "", "bearer"),
                    ("missing-executor", "99999", {"snapshot_id": A}, "", "bearer"),
                    ("missing-snapshot", str(eid), {"snapshot_id": 99999}, "", "bearer"),
                    ("wrong-owner", "1", {"snapshot_id": A}, "", "bearer"),
                    ("zero-id", str(eid), {"snapshot_id": 0}, "", "bearer"),
                    ("negative-id", str(eid), {"snapshot_id": -1}, "", "bearer"),
                    ("anonymous", str(eid), {"snapshot_id": A}, "", "none"),
                    ("cookie-csrf", str(eid), {"snapshot_id": A}, "", "cookie"),
                    ("unavailable-diff", str(eid), {"snapshot_id": A, "include_diff": True}, "unavailable", "bearer"),
                    ("unavailable-no-diff", str(eid), {"snapshot_id": A}, "unavailable", "bearer"),
                    ("legacy", str(eid), {"snapshot_id": A, "include_diff": True}, "legacy", "bearer"),
                    ("checksum", str(eid), {"snapshot_id": A, "include_diff": True}, "checksum", "bearer"),
                ]:
                    request_path = f"/api/executors/{suffix}/rollback/preview"
                    request = client.build_request("POST", request_path, **({"json": body} if body is not None else {}))
                    if auth_mode != "bearer":
                        del request.headers["Authorization"]
                    if auth_mode == "cookie":
                        request.headers["Cookie"] = "releasetracker-access=" + token.access_token
                    integrity = await (await db.execute("SELECT snapshot_format_version,snapshot_sha256,snapshot_size_bytes FROM executor_snapshots WHERE id=?", (A,))).fetchone()
                    try:
                        if fault == "legacy":
                            await db.execute("UPDATE executor_snapshots SET snapshot_format_version=NULL,snapshot_sha256=NULL,snapshot_size_bytes=NULL WHERE id=?", (A,))
                        elif fault == "checksum":
                            await db.execute("UPDATE executor_snapshots SET snapshot_sha256=? WHERE id=?", ("0" * 64, A))
                        await db.commit()
                        with patch("releasetracker.services.recovery_diff.capture_current", AsyncMock(side_effect=RuntimeError("fixture-private-token") if fault == "unavailable" else lambda *a, **k: live)):
                            response = await client.send(request)
                    finally:
                        await db.execute("UPDATE executor_snapshots SET snapshot_format_version=?,snapshot_sha256=?,snapshot_size_bytes=? WHERE id=?", (*integrity, A))
                        await db.commit()
                    cases.append(dict(label=label, path=request_path, body=body, fault=fault, auth=auth_mode, status=response.status_code, response=response.json()))
                data["http"] = cases
                print(f"{len(cases)} released rollback preview HTTP responses; no recovery attempted")
                database_path().with_name("rollback-confirmation.json").write_text(
                    json.dumps(data)
                )
    finally:
        await store.close()


asyncio.run(main())
