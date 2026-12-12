"""Released plan HTTP contracts; synthetic evidence, no runtime or deployment worker."""

import asyncio
import json
import secrets
import shutil
import subprocess
from dataclasses import asdict, replace
from pathlib import Path
from types import SimpleNamespace

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import tasks
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_plan import TargetEvidence
from releasetracker.services.recovery_diff import changed_lines
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage.sqlite_deployment_admission import DeploymentAdmissionStore
from releasetracker.versioning import SELECTION_RULES_VERSION


async def main():
    root = Path("/replay")
    subprocess.run(["/app/backend/scripts/docker-entrypoint.sh", "migrate"], check=True, capture_output=True)
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    base = SQLiteStorage(str(database_path()), keys)
    await base.initialize()
    lines, truncated = changed_lines({"image": "nginx:1.0.0"}, {"image": "nginx:1.1.0"})
    evidence = TargetEvidence(runtime_identity="engine", target_identity="container", configuration={"current_image": "nginx:1.0.0"}, markers=({},), recovery="container_config", configuration_diff={"scope": "container_config", "lines": lines, "truncated": truncated})
    try:
        await base.create_credential(Credential(name="fixture", type="github", token="synthetic-proof"))
        auth = AuthService(base, keys)
        await auth.ensure_admin_user()
        user = await base.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await base.update_user_password(user.id, pwd_context.hash(password))
        _, token = await auth.login(LoginRequest(username="admin", password=password))
        (root / "access").write_text(token.access_token)
        db = await base._get_connection()
        await db.executescript("""INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'fixture',1,'now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'image','container','now','now'); INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'fixture','docker',1,'{}','now','now'); INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'stable',1,'manual','{"mode":"container","container_name":"fixture"}','now','now');""")
        payload = {"executor_id": 1, "manual": True, "selection_revision": SELECTION_RULES_VERSION, "config_identity": "fixture", "targets": [{"source_id": 1, "channel": "stable", "target": ["1.1.0", "sha256:" + "a" * 64]}]}
        await db.execute("INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,due_at,created_at,updated_at,owner,lease_until) VALUES(100,'deploy','fixture','fixture','fixture','running',?,0,0,0,0,0,'owner',500)", (json.dumps(payload),))
        await db.commit()
        await DeploymentAdmissionStore(base).stage(await base.tasks.get(100), evidence, now=102)
        await db.execute("VACUUM INTO ?", (str(root / "base.db"),))
    finally:
        await base.close()
    labels = ["stored", "refresh", "expired", "changed", "unavailable", "missing-plan", "deleted", "revoked", "non-admin", "approved", "blocked", "unauthenticated", "cookie", "bad-id", "bad-refresh", "repeated-refresh"]
    approval_labels = ["fresh", "legacy", "expired", "changed", "unavailable", "missing-task", "missing-plan", "deleted", "revoked", "non-admin", "approved", "unauthenticated", "no-csrf", "bad-id", "wrong-fingerprint", "wrong-plan", "missing-review", "false-review", "string-review", "null-fingerprint", "bad-plan", "fractional-plan", "string-plan", "float-plan", "extra-fields"]
    labels.extend("approve-" + name for name in approval_labels)
    original_approve = DeploymentAdmissionStore.approve
    async def fixed_approve(self, task_id, plan_id, fingerprint, actor, **kwargs):
        return await original_approve(self, task_id, plan_id, fingerprint, actor, now=103, **kwargs)
    DeploymentAdmissionStore.approve = fixed_approve
    original_stage = DeploymentAdmissionStore.stage
    async def fixed_stage(self, task, ev):
        return await original_stage(self, task, ev, now=103)
    DeploymentAdmissionStore.stage = fixed_stage
    tasks.time = SimpleNamespace(time=lambda: 103)
    for label in labels:
        approval = label.startswith("approve-")
        mode = label.removeprefix("approve-")
        folder = root / label
        folder.mkdir()
        shutil.copyfile(root / "base.db", folder / "working.db")
        store = SQLiteStorage(str(folder / "working.db"), keys)
        await store.initialize()
        try:
            db = await store._get_connection()
            mutations = {
                "expired": "UPDATE deployment_plans SET expires_at=100",
                "deleted": "DELETE FROM executors WHERE id=1",
                "revoked": "DELETE FROM sessions",
                "non-admin": "UPDATE settings SET value='999' WHERE key='system.admin_user_id'",
                "approved": "UPDATE tasks SET approval_pending=0; UPDATE deployment_plans SET state='approved'",
                "blocked": "UPDATE deployment_plans SET state='blocked'",
                "legacy": "UPDATE deployment_plans SET summary=json_remove(summary,'$.configuration_diff')",
                "missing-plan": "DELETE FROM deployment_admission_events; DELETE FROM deployment_plans",
            }
            if mode in mutations:
                await db.executescript(mutations[mode])
                await db.commit()
            await db.execute("VACUUM INTO ?", (str(folder / "releases.db"),))
            shutil.copyfile(system_secrets_path(), folder / "system-secrets.json")
            ev = replace(evidence, configuration={"current_image": "nginx:0.9.0"}) if mode == "changed" else evidence
            reads = 0
            async def collect(self, executor, task):
                nonlocal reads
                reads += 1
                assert executor.id == 1 and task["id"] == 100
                if mode == "unavailable":
                    raise RuntimeError("private-runtime-token")
                return ev
            DeployTasks._collect_admission_evidence = collect
            app = FastAPI()
            app.include_router(tasks.router)
            app.state.storage = store
            app.state.system_key_manager = keys
            app.dependency_overrides[tasks.get_executor_scheduler] = lambda: SimpleNamespace()
            url = "/api/tasks/100/deployment-plan?refresh=true"
            if label in {"stored", "expired", "cookie", "blocked"}:
                url = "/api/tasks/100/deployment-plan"
            elif label == "missing-plan":
                url = "/api/tasks/404/deployment-plan"
            elif label == "bad-id":
                url = "/api/tasks/nope/deployment-plan"
            elif label == "bad-refresh":
                url = "/api/tasks/100/deployment-plan?refresh=nope"
            elif label == "repeated-refresh":
                url = "/api/tasks/100/deployment-plan?refresh=false&refresh=yes"
            method, body = "GET", None
            if approval:
                method, url = "POST", "/api/tasks/100/approve"
                if mode == "missing-task":
                    url = "/api/tasks/404/approve"
                elif mode == "bad-id":
                    url = "/api/tasks/nope/approve"
                plan = await DeploymentAdmissionStore(store).latest(100)
                body = {"plan_id": plan["id"] if plan else 1, "fingerprint": plan["fingerprint"] if plan else "missing", "plan_reviewed": True}
                if mode == "wrong-fingerprint": body["fingerprint"] = "old"
                if mode == "wrong-plan": body["plan_id"] += 1
                if mode == "missing-review": body.pop("plan_reviewed")
                if mode == "false-review": body["plan_reviewed"] = False
                if mode == "string-review": body["plan_reviewed"] = "true"
                if mode == "null-fingerprint": body["fingerprint"] = None
                if mode == "bad-plan": body["plan_id"] = "bad"
                if mode == "fractional-plan": body["plan_id"] = 1.5
                if mode == "string-plan": body["plan_id"] = str(body["plan_id"])
                if mode == "float-plan": body["plan_id"] = float(body["plan_id"])
                if mode == "extra-fields": body["unexpected"] = "ignored"
            headers = {"Authorization": "Bearer " + token.access_token}
            if mode in {"cookie", "no-csrf"}:
                headers = {"Cookie": "releasetracker-access=" + token.access_token}
            elif mode == "unauthenticated":
                headers = {}
            async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://fixture") as client:
                response = await client.request(method, url, headers=headers, json=body)
            assert "private-runtime-token" not in response.text
            snapshot = {}
            for table in ["tasks", "deployment_plans", "managed_targets", "deployment_admission_events", "executor_run_history"]:
                query = f"SELECT * FROM {table} ORDER BY rowid"
                rows = [dict(row) for row in await (await db.execute(query)).fetchall()]
                for row in rows:
                    for key in ("summary", "payload", "result"):
                        if row.get(key) is not None:
                            row[key] = json.loads(row[key])
                snapshot[table] = {"query": query, "rows": rows}
            (folder / "check.json").write_text(json.dumps({"url": url, "method": method, "request_body": body, "mode": mode, "code": response.status_code, "body": response.json(), "reads": reads, "evidence": asdict(ev), "snapshot": snapshot}))
        finally:
            await store.close()
    (root / "cases.json").write_text(json.dumps(labels))
    print(f"{len(labels)} released plan HTTP cases; synthetic evidence only")


asyncio.run(main())
