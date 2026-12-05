"""Exercise the released stage/approve/reclaim/read-only verify workflow. No adapter is opened."""

import asyncio, json, shutil, subprocess
from dataclasses import asdict, replace
from pathlib import Path
from releasetracker.models import Credential
from releasetracker.versioning import SELECTION_RULES_VERSION
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.deployment_plan import TargetEvidence
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage.sqlite_deployment_admission import (
    DeploymentAdmissionStore,
    AdmissionConflict,
)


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
            Credential(name="proof", type="github", token="fixture-pair")
        )
        db = await store._get_connection()
        await db.executescript(
            """INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'fixture',1,'2026-01-01','2026-01-01');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'image','container','2026-01-01','2026-01-01');INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'offline','docker',1,'{"socket":"unix:///not-mounted/docker.sock"}','2026-01-01','2026-01-01');INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'stable',1,'manual','{"mode":"container","container_name":"fixture"}','2026-01-01','2026-01-01');"""
        )
        admission = DeploymentAdmissionStore(store)
        ev = TargetEvidence(
            runtime_identity="synthetic-engine",
            target_identity="synthetic-container",
            configuration={"current_image": "nginx:1.0.0"},
            markers=({},),
            recovery="container_config",
        )
        p = {
            "executor_id": 1,
            "manual": True,
            "config_identity": "fixture",
            "selection_revision": SELECTION_RULES_VERSION,
            "targets": [
                {
                    "source_id": 1,
                    "channel": "stable",
                    "target": ["1.1.0", "sha256:" + "a" * 64],
                }
            ],
        }
        queued = await store.tasks.enqueue(
            kind="deploy",
            resource_key="deployment-mutations",
            dedupe_key="fixture",
            target_label="fixture",
            trigger_mode="manual",
            payload=p,
            now=100,
        )
        c = await store.tasks.claim("deploy", now=101)
        plan = await admission.stage(c, ev, now=102)
        assert plan["state"] == "pending", (plan["state"], plan["reason"])
        approved = await admission.approve(
            queued["id"],
            plan["id"],
            plan["fingerprint"],
            "fixture-admin",
            now=103,
            not_before=200,
        )
        c = await store.tasks.claim("deploy", now=200)
        assert c and (await admission.stage(c, ev, now=200))["state"] == "approved"
        await db.execute("UPDATE tasks SET lease_until=10000 WHERE id=?", (c["id"],))
        await db.commit()
        out = []
        for label, request, observed, now in [
            ("valid", c, ev, 201),
            (
                "drift",
                c,
                replace(ev, configuration={"current_image": "nginx:0.9"}),
                201,
            ),
            ("wrong-owner", dict(c, owner="different"), ev, 201),
            ("changed-payload", dict(c, payload=dict(p, manual=False)), ev, 201),
            ("expiry", c, ev, approved["expires_at"]),
            ("lease-expiry", c, ev, 10000),
        ]:
            try:
                r = await admission.verify_before_write(request, observed, now=now)
                result = "ok"
                assert r["id"] == plan["id"]
            except AdmissionConflict as exc:
                result = str(exc)
            assert (result == "ok") == (label == "valid")
            out.append(
                dict(
                    label=label,
                    owner=request["owner"],
                    payload=request["payload"],
                    evidence=asdict(observed),
                    now=now,
                    result=result,
                )
            )
        installation = await admission.installation_id()
        prefix = "releasetracker.io/"
        for task_id, executor_id, target_id in [
            (10010, 9001, "archived-a"),
            (10020, 9002, "archived-b"),
        ]:
            await db.execute(
                "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(?,'deploy',?,?,'fixture','succeeded','{}','{\"mutation_started\":true}',0,1,0,0,0)",
                (task_id, target_id, target_id),
            )
            await db.execute(
                "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(?,?,?,?, 'fixture',?,'fixture','{}','applied','unmanaged',0,50,1,'admin')",
                (task_id, task_id, executor_id, target_id, ev.identity_key),
            )

        def marker(target, task_id):
            return {
                prefix + "managed-by": installation,
                prefix + "target-id": target,
                prefix + "schema": "1",
                prefix + "deployment-id": str(task_id),
            }

        a, b = marker("archived-a", 10010), marker("archived-b", 10020)
        current = marker(plan["target_id"], c["id"])
        ownership = []
        for label, markers in [
            ("missing", []),
            ("current", [current]),
            ("archived-single", [a]),
            ("archived-same", [a, a]),
            ("archived-mixed", [a, b]),
            ("archived-current", [a, current]),
            ("foreign", [a, dict(b, **{prefix + "managed-by": "foreign"})]),
            ("wrong-task", [dict(a, **{prefix + "deployment-id": "10020"})]),
            ("no-owner", [dict(a, **{prefix + "managed-by": None})]),
            ("wrong-schema", [dict(a, **{prefix + "schema": "2"})]),
            ("unproven", [marker("no-proof", 10010)]),
        ]:
            observed = replace(ev, markers=markers)
            reason = await admission._ownership_reason(
                db, observed, installation, plan["target_id"]
            )
            ownership.append(
                dict(label=label, evidence=asdict(observed), reason=reason or "")
            )
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        (root / "checks.json").write_text(
            json.dumps(
                dict(task=c["id"], plan=plan["id"], checks=out, ownership=ownership)
            )
        )
        print(
            f"{len(out)} released checks against an explicitly approved and reclaimed deployment; zero mutations"
        )
    finally:
        await store.close()


asyncio.run(main())
