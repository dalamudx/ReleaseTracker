"""Replay admission staging against released storage; all runtime evidence is synthetic."""

import asyncio
import json
import shutil
import subprocess
import uuid
from dataclasses import asdict, replace
from pathlib import Path

from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.deployment_plan import TargetEvidence, fingerprint
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage.sqlite_deployment_admission import DeploymentAdmissionStore
from releasetracker.versioning import SELECTION_RULES_VERSION


async def main():
    root = Path("/replay")
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    base = SQLiteStorage(str(database_path()), keys)
    await base.initialize()
    try:
        await base.create_credential(
            Credential(name="fixture", type="github", token="fixture-pair")
        )
        db = await base._get_connection()
        await db.executescript(
            """INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'fixture',1,'now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'image','container','now','now'); INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'fixture','docker',1,'{}','now','now'); INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'stable',1,'manual','{}','now','now');"""
        )
        await db.execute("VACUUM INTO ?", (str(root / "base.db"),))
    finally:
        await base.close()
    cases = [
        "unmanaged",
        "managed",
        "configuration-drift",
        "missing-baseline",
        "missing-markers",
        "foreign-owner",
        "wrong-schema",
        "identity-changed",
        "occupied",
        "archived-occupant",
        "manual-rules",
        "truncated-diff",
        "reuse-pending",
        "reuse-approved",
        "changed-approved",
        "expired-approved",
        "cancelled-plan",
        "applied-plan",
        "pending-baseline",
        "already-started",
        "attempt-started",
        "lost-lease",
        "changed-payload",
        "restore-rollout",
        "restore-lost",
        "restore-wrong-hash",
        "restore-latest-failed",
        "helm-legacy",
        "helm-external-chart",
        "helm-no-proof",
        "helm-marker-other",
        "helm-missing-version",
        "helm-reconciled",
        "helm-reconciled-no-actor",
        "helm-approved-refresh",
    ]
    for label in cases:
        folder = root / label
        folder.mkdir()
        working = folder / "working.db"
        shutil.copyfile(root / "base.db", working)
        store = SQLiteStorage(str(working), keys)
        await store.initialize()
        try:
            db = await store._get_connection()
            admission = DeploymentAdmissionStore(store)
            installation = await admission.installation_id()
            target = uuid.uuid5(uuid.UUID(installation), "1").hex
            markers = (
                {
                    "releasetracker.io/managed-by": installation,
                    "releasetracker.io/target-id": target,
                    "releasetracker.io/schema": "1",
                    "releasetracker.io/deployment-id": "99",
                },
            )
            ev = TargetEvidence(
                runtime_identity="synthetic-engine",
                target_identity="synthetic-target",
                configuration={"current_image": "nginx:1.0.0"},
                markers=({},),
                recovery="container_config",
            )
            p = {
                "executor_id": 1,
                "manual": True,
                "selection_revision": SELECTION_RULES_VERSION,
                "config_identity": "fixture",
                "targets": [
                    {
                        "source_id": 1,
                        "channel": "stable",
                        "target": ["1.1.0", "sha256:" + "a" * 64],
                    }
                ],
            }
            await db.execute(
                "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,due_at,created_at,updated_at,owner,lease_until) VALUES(100,'deploy','deployment-mutations','fixture','fixture','running',?,0,0,0,0,0,'owner',500)",
                (json.dumps(p, sort_keys=True),),
            )
            managed = label in {
                "managed",
                "configuration-drift",
                "missing-baseline",
                "missing-markers",
                "foreign-owner",
                "wrong-schema",
                "identity-changed",
                "pending-baseline",
            } or label.startswith("restore-")
            if managed:
                ev = replace(ev, markers=markers)
                baseline = ev.evidence_hash
                if label in {"missing-baseline", "restore-lost", "restore-wrong-hash"}:
                    baseline = None
                elif label == "configuration-drift" or label.startswith("restore-"):
                    baseline = "previous-baseline"
                identity = (
                    "different-identity"
                    if label == "identity-changed"
                    else ev.identity_key
                )
                await db.execute(
                    "INSERT INTO managed_targets(target_id,executor_id,identity_key,baseline,last_task_id,created_at,updated_at) VALUES(?,1,?,?,99,0,0)",
                    (target, identity, baseline),
                )
            if label == "missing-markers":
                ev = replace(ev, markers=({},))
            if label == "foreign-owner":
                ev = replace(
                    ev,
                    markers=(
                        dict(markers[0], **{"releasetracker.io/managed-by": "foreign"}),
                    ),
                )
            if label == "wrong-schema":
                ev = replace(
                    ev, markers=(dict(markers[0], **{"releasetracker.io/schema": "2"}),)
                )
            if label in {"occupied", "archived-occupant"}:
                if label == "occupied":
                    await db.execute(
                        "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(2,'other','docker',1,'fixture',1,'manual','{}','now','now')"
                    )
                await db.execute(
                    "INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('other',2,?,0,0)",
                    (ev.identity_key,),
                )
            if label == "manual-rules":
                p["selection_revision"] = SELECTION_RULES_VERSION - 1
                await db.execute(
                    "UPDATE tasks SET payload=? WHERE id=100",
                    (json.dumps(p, sort_keys=True),),
                )
            if label == "truncated-diff":
                ev = replace(ev, configuration_diff={"truncated": True})
            if label == "already-started":
                await db.execute(
                    "UPDATE tasks SET result=? WHERE id=100",
                    (json.dumps({"mutation_started": True}),),
                )
            if label == "attempt-started":
                await db.execute("UPDATE tasks SET attempts=1 WHERE id=100")
            if label == "lost-lease":
                await db.execute("UPDATE tasks SET lease_until=100 WHERE id=100")
            if label == "changed-payload":
                p["config_identity"] = "different"
            if label == "pending-baseline" or label.startswith("restore-"):
                result = {"mutation_started": True, "mutation_complete": True}
                if label == "pending-baseline":
                    result["baseline_status"] = "pending"
                state = "failed" if label == "restore-latest-failed" else "succeeded"
                await db.execute(
                    "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(99,'deploy','previous','previous','fixture',?,?,?,0,1,0,0,0)",
                    (state, json.dumps({"executor_id": 1}), json.dumps(result)),
                )
                if label.startswith("restore-"):
                    await db.execute(
                        "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(99,99,1,?,'previous',?,'previous',?,'applied','unmanaged',0,50,1,'admin')",
                        (
                            target,
                            ev.identity_key,
                            json.dumps(
                                {"desired_configuration_hash": "configuration-hash"}
                            ),
                        ),
                    )
                    ev = replace(
                        ev,
                        baseline_task_id=99,
                        pre_rollout_hash="previous-baseline",
                        configuration_hash="wrong"
                        if label == "restore-wrong-hash"
                        else "configuration-hash",
                    )
            if label.startswith("helm-"):
                current = {
                    "mode": "helm_release",
                    "namespace": "fixture",
                    "release_name": "fixture",
                    "chart_name": "fixture",
                }
                ref = dict(
                    current,
                    chart_version="1.0.0",
                    chart_digest="sha256:" + "b" * 64,
                    chart_revision=1,
                    app_version="1",
                )

                def identity(value):
                    return fingerprint(
                        [
                            "synthetic-engine",
                            fingerprint({"mode": "helm_release", "target": value}),
                        ]
                    )

                previous = {
                    k: v
                    for k, v in ref.items()
                    if k not in {"chart_version", "chart_digest", "chart_revision"}
                }
                reconciled = label.startswith("helm-reconciled")
                original = 98 if reconciled else 99
                owner_identity = identity(previous) if reconciled else identity(ref)
                ev = replace(
                    ev,
                    target_identity=fingerprint(
                        {"mode": "helm_release", "target": current}
                    ),
                    recovery="helm_revision",
                    configuration={
                        "target": current,
                        "current_chart_version": "2.0.0"
                        if label == "helm-external-chart"
                        else "1.0.0",
                    },
                    markers=(
                        dict(markers[0], **{"releasetracker.io/deployment-id": "99"}),
                    ),
                )
                p["targets"] = [
                    {
                        "source_id": 1,
                        "channel": "stable",
                        "chart_version": "1.1.0",
                        "chart_digest": "sha256:" + "a" * 64,
                    }
                ]
                await db.execute(
                    "UPDATE tasks SET payload=? WHERE id=100",
                    (json.dumps(p, sort_keys=True),),
                )
                await db.execute(
                    "INSERT INTO managed_targets(target_id,executor_id,identity_key,baseline,last_task_id,created_at,updated_at) VALUES(?,1,?,?,?,0,0)",
                    (target, owner_identity, "helm-baseline", original),
                )
                oldpayload = {"executor_id": 1, "targets": [{"chart_version": "1.0.0"}]}
                await db.execute(
                    "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(?,'deploy','previous','previous','fixture','succeeded',?,?,0,1,0,0,0)",
                    (
                        original,
                        json.dumps(oldpayload),
                        json.dumps(
                            {"mutation_started": True, "mutation_complete": True}
                        ),
                    ),
                )
                await db.execute(
                    "INSERT INTO executor_run_history(id,executor_id,started_at,status,diagnostics,created_at) VALUES(99,1,'now','success','{}','now')"
                )
                await db.execute(
                    "INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state) VALUES(?,99,1,'fixture',?,'{}','{}',0,0,0,'completed')",
                    (original, json.dumps({"target_ref": ref})),
                )
                await db.execute(
                    "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(?,?,1,?,'old',?,'old','{}','applied','unmanaged',0,50,1,'admin')",
                    (original, original, target, identity(ref)),
                )
                if label == "helm-no-proof":
                    await db.execute("UPDATE deployment_plans SET approved_at=NULL")
                if label == "helm-marker-other":
                    ev = replace(
                        ev,
                        markers=(
                            dict(
                                markers[0], **{"releasetracker.io/deployment-id": "98"}
                            ),
                        ),
                    )
                if label == "helm-missing-version":
                    ev = replace(
                        ev,
                        configuration={
                            "target": current,
                            "current_chart_version": None,
                        },
                    )
                if reconciled:
                    resolution = {"actor": "admin", "at": 1}
                    if label == "helm-reconciled-no-actor":
                        resolution.pop("actor")
                    result = {"mutation_started": True, "manual_resolution": resolution}
                    await db.execute(
                        "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,error_code,max_retries,attempts,due_at,created_at,updated_at) VALUES(99,'deploy','reconciled','reconciled','fixture','failed',?,?,'operator_reconciled',0,1,0,0,0)",
                        (json.dumps(oldpayload), json.dumps(result)),
                    )
                    h = {
                        "previous_identity_key": identity(ref),
                        "origin_identity_key": identity(ref),
                        "task_id": 98,
                        "baseline": "helm-baseline",
                    }
                    await db.execute(
                        "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(99,99,1,?,'old',?,'old',?,'approved','unmanaged',0,50,1,'admin')",
                        (
                            target,
                            owner_identity,
                            json.dumps({"helm_identity_review": h}),
                        ),
                    )
            await db.commit()
            task = {
                "id": 100,
                "owner": "owner",
                "payload": p,
                "target_label": "fixture",
            }
            if label in {
                "reuse-pending",
                "reuse-approved",
                "helm-approved-refresh",
                "changed-approved",
                "expired-approved",
                "cancelled-plan",
                "applied-plan",
            }:
                old = await admission.stage(task, ev, now=100)
                if label in {
                    "reuse-approved",
                    "changed-approved",
                    "expired-approved",
                    "helm-approved-refresh",
                }:
                    await admission.approve(
                        100, old["id"], old["fingerprint"], "fixture-admin", now=101
                    )
                if label == "changed-approved":
                    ev = replace(ev, configuration={"current_image": "nginx:0.9.0"})
                if label == "expired-approved":
                    await db.execute("UPDATE deployment_plans SET expires_at=101")
                if label == "cancelled-plan":
                    await db.execute("UPDATE deployment_plans SET state='cancelled'")
                if label == "applied-plan":
                    await db.execute("UPDATE deployment_plans SET state='applied'")
                await db.execute(
                    "UPDATE tasks SET state='running',owner='owner',lease_until=500 WHERE id=100"
                )
                await db.commit()
            await db.execute("VACUUM INTO ?", (str(folder / "releases.db"),))
            shutil.copyfile(system_secrets_path(), folder / "system-secrets.json")
            plan = None
            error = ""
            try:
                plan = await admission.stage(task, ev, now=102)
            except ValueError as exc:
                error = str(exc)
            snapshot = {}
            for table, query in {
                "tasks": "SELECT id,state,approval_pending,owner,lease_until,due_at,updated_at,error_code,result,attempts FROM tasks ORDER BY id",
                "plans": "SELECT * FROM deployment_plans ORDER BY id",
                "targets": "SELECT * FROM managed_targets ORDER BY target_id",
                "events": "SELECT * FROM deployment_admission_events ORDER BY id",
                "runs": "SELECT id,status FROM executor_run_history ORDER BY id",
            }.items():
                rows = await (await db.execute(query)).fetchall()
                values = [dict(row) for row in rows]
                for row in values:
                    for key in ("summary", "payload", "result"):
                        if key in row and row[key] is not None:
                            row[key] = json.loads(row[key])
                snapshot[table] = {"query": query, "rows": values}
            (folder / "check.json").write_text(
                json.dumps(
                    {
                        "task": task,
                        "evidence": asdict(ev),
                        "plan": plan,
                        "error": error,
                        "snapshot": snapshot,
                    }
                )
            )
        finally:
            await store.close()
    (root / "cases.json").write_text(json.dumps(cases))
    print(f"{len(cases)} released admission staging snapshots; no runtime calls")


asyncio.run(main())
