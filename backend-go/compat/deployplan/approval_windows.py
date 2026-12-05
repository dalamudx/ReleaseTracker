"""Released approval scheduling; synthetic plans, no worker or runtime connection."""

import asyncio
from dataclasses import asdict
from datetime import datetime
import json
from pathlib import Path
import shutil
import subprocess

from releasetracker.config import MaintenanceWindowConfig
from releasetracker.executor_scheduler import ExecutorScheduler
from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.deployment_plan import TargetEvidence
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage.sqlite_deployment_admission import (
    DeploymentAdmissionStore,
    AdmissionConflict,
)
from releasetracker.versioning import SELECTION_RULES_VERSION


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
            Credential(name="proof", type="github", token="fixture-proof")
        )
        db = await store._get_connection()
        await db.executescript("""INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'unused','docker','{}','2026-01-01','2026-01-01');
        INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'maintenance_window','{}','2026-01-01','2026-01-01');""")
        admission = DeploymentAdmissionStore(store)
        evidence = TargetEvidence(
            runtime_identity="synthetic",
            target_identity="fixture",
            configuration={"current_image": "nginx:1.0.0"},
            markers=({},),
            recovery="container_config",
        )
        cases = []
        for label, stamp, zone, start, end, days, manual in [
            (
                "before",
                "2025-01-06T00:00:00+00:00",
                "Asia/Shanghai",
                "10:00",
                "11:00",
                [0],
                False,
            ),
            (
                "within",
                "2025-01-06T02:15:00+00:00",
                "Asia/Shanghai",
                "10:00",
                "11:00",
                [0],
                False,
            ),
            (
                "manual",
                "2025-01-06T00:00:00+00:00",
                "Asia/Shanghai",
                "10:00",
                "11:00",
                [0],
                True,
            ),
            (
                "Monday-early",
                "2025-01-05T17:00:00+00:00",
                "Asia/Shanghai",
                "23:00",
                "02:00",
                [0],
                False,
            ),
            (
                "fall-first",
                "2025-11-02T05:10:00+00:00",
                "America/New_York",
                "01:30",
                "01:31",
                [],
                False,
            ),
            (
                "fall-repeat",
                "2025-11-02T06:10:00+00:00",
                "America/New_York",
                "01:30",
                "01:31",
                [],
                False,
            ),
            ("missing", "2025-01-06T00:00:00+00:00", "UTC", None, None, [], False),
        ]:
            now = datetime.fromisoformat(stamp)
            payload = {
                "executor_id": 1,
                "manual": manual,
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
            task = await store.tasks.enqueue(
                kind="deploy",
                resource_key="deployment-mutations",
                dedupe_key=label,
                target_label="fixture",
                trigger_mode="manual" if manual else "automatic",
                payload=payload,
                now=now.timestamp(),
            )
            task = await store.tasks.claim("deploy", now=now.timestamp())
            assert task is not None
            plan = await admission.stage(task, evidence, now=now.timestamp())
            assert plan["state"] == "pending"
            window = (
                MaintenanceWindowConfig(
                    start_time=start, end_time=end, days_of_week=days
                )
                if start
                else None
            )
            scheduler = object.__new__(ExecutorScheduler)
            scheduler._system_timezone = zone
            scheduler._now_provider = lambda: now
            delay = (
                scheduler._seconds_until_next_maintenance_window(window)
                if not manual
                else 0
            )
            cases.append(
                dict(
                    label=label,
                    task=task["id"],
                    plan=plan["id"],
                    fingerprint=plan["fingerprint"],
                    now=now.timestamp(),
                    zone=zone,
                    window=window.model_dump() if window else None,
                    delay=delay,
                )
            )
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        for case in cases:
            try:
                plan = await admission.approve(
                    case["task"],
                    case["plan"],
                    case["fingerprint"],
                    "fixture-admin",
                    now=case["now"],
                    not_before=case["now"] + case["delay"] if case["delay"] else None,
                )
            except AdmissionConflict as exc:
                assert (
                    case["label"] == "fall-repeat"
                    and str(exc) == "invalid_approval_window"
                )
                assert case["delay"] == -2400
                assert (await store.tasks.get(case["task"]))["approval_pending"]
                # Confirmed local-clock semantics: the second 01:30 is twenty minutes ahead.
                case["original_error"] = str(exc)
                case["due"] = case["now"] + 1200
                case["expected"] = dict(
                    state="approved",
                    expires_at=case["due"] + 1800,
                    approved_at=case["now"],
                    approved_by="fixture-admin",
                )
                continue
            task = await store.tasks.get(case["task"])
            case["expected"] = {
                key: plan[key]
                for key in ["state", "expires_at", "approved_at", "approved_by"]
            }
            case["due"] = task["due_at"]
            assert not task["approval_pending"] and task["attempts"] == 0
        (root / "approval-windows.json").write_text(
            json.dumps(dict(evidence=asdict(evidence), cases=cases))
        )
        print(f"{len(cases)} released approval schedules; no attempts or remote writes")
    finally:
        await store.close()


asyncio.run(main())
