"""Construct a synthetic, valid old instance inside an empty, networkless container."""

import asyncio
from contextlib import closing
import hashlib
import json
from pathlib import Path
import secrets
import sqlite3
import subprocess
import sys

from releasetracker.models import ExecutorSnapshot, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.deployment_plan import TargetEvidence, plan_fingerprint
from releasetracker.services.instance_backup import InstanceBackup
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


ROOT = database_path().parent
STAMP = "2000-01-01T00:00:00+00:00"
DATA = {
    "kind": "synthetic-workload",
    "containers": [{"name": "web", "image": "nginx:1.26"}],
}


def invoke(*args):
    p = subprocess.run(
        args, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=30
    )
    if p.returncode:
        raise RuntimeError(
            f"1.1.19 command failed: {args[3] if args[0] == sys.executable else args[-1]}"
        )


async def populate():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(admin.id, pwd_context.hash(password))
        _, pair = await auth.login(LoginRequest(username="admin", password=password))
        if sys.argv[1:] == ["preflight"]:
            me = await auth.get_current_user(pair.access_token)
            with (Path("/vectors") / "identity.json").open("x") as f:
                json.dump(
                    {"access": pair.access_token, "me": me.model_dump(mode="json")}, f
                )
        notifier = await store.create_notifier(
            {
                "name": "synthetic",
                "type": "webhook",
                "url": "https://sink.invalid/notify",
                "events": ["new_release"],
                "enabled": True,
            }
        )
        payload = {
            "executor_id": 1,
            "config_identity": "synthetic",
            "targets": [{"service": "web", "deploy_alias": "1.26"}],
        }
        task = await store.tasks.enqueue(
            kind="deploy",
            resource_key="executor:1",
            dedupe_key="deploy:fixture",
            target_label="synthetic",
            payload=payload,
            trigger_mode="manual",
            now=100,
        )
        evidence = TargetEvidence(
            "runtime:1", "workload:1", DATA, (), "workload_images"
        )
        with closing(sqlite3.connect(database_path())) as db, db:
            db.execute("PRAGMA foreign_keys=ON")
            db.execute(
                "INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'synthetic',0,?,?)",
                (STAMP, STAMP),
            )
            db.execute(
                "INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'registry','container',?,?)",
                (STAMP, STAMP),
            )
            db.execute(
                "INSERT INTO runtime_connections(id,name,type,enabled,created_at,updated_at) VALUES(1,'offline','kubernetes',0,?,?)",
                (STAMP, STAMP),
            )
            db.execute(
                "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'isolated','kubernetes',1,'synthetic',0,'manual',?,?,?)",
                (json.dumps({"mode": "kubernetes_workload"}), STAMP, STAMP),
            )
            db.execute(
                "INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',1,'stable',?,?)",
                (STAMP, STAMP),
            )
            db.execute("UPDATE tasks SET approval_pending=1 WHERE id=?", (task["id"],))
            db.execute(
                "INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('test',1,?,100,100)",
                (evidence.identity_key,),
            )
            db.execute(
                "INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(?,1,'test',?,?,?,'{}','pending','marker_missing',100,200)",
                (
                    task["id"],
                    plan_fingerprint(task, evidence),
                    evidence.identity_key,
                    evidence.evidence_hash,
                ),
            )
            db.execute(
                "INSERT INTO release_notification_outbox(notifier_id,event,dedupe_key,release,available_at,created_at) VALUES(?,'new_release','fixture',?,100,100)",
                (
                    notifier.id,
                    json.dumps(
                        {
                            "name": "synthetic",
                            "tracker_name": "synthetic",
                            "version": "1.26",
                            "tag_name": "1.26",
                            "tracker_type": "container",
                            "prerelease": False,
                            "published_at": STAMP,
                        }
                    ),
                ),
            )
        sid = await store.create_executor_snapshot(
            ExecutorSnapshot(
                executor_id=1, snapshot_data=DATA, locked=True, trigger="manual"
            )
        )
        snap = await store.get_executor_snapshot_by_id(1, sid)
        assert snap.snapshot_data == DATA
        return await InstanceBackup(store, keys).create()
    finally:
        await store.close()


def rows(path):
    sql = {
        "sessions": "SELECT count(*) FROM sessions",
        "bindings": "SELECT count(*) FROM executor_service_bindings b JOIN aggregate_tracker_sources s ON s.id=b.tracker_source_id JOIN executors e ON e.id=b.executor_id",
        "snapshots": "SELECT count(*) FROM executor_snapshots WHERE locked=1",
        "pending_approvals": "SELECT count(*) FROM deployment_plans p JOIN tasks t ON p.task_id=t.id WHERE p.state='pending' AND t.approval_pending=1",
        "undelivered": "SELECT count(*) FROM release_notification_outbox o JOIN notifiers n ON n.id=o.notifier_id WHERE status='pending'",
    }
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as db:
        assert not db.execute("PRAGMA foreign_key_check").fetchall()
        return {k: db.execute(q).fetchone()[0] for k, q in sql.items()}


assert not database_path().exists()
ROOT.mkdir(parents=True, exist_ok=True)
invoke("/app/backend/scripts/docker-entrypoint.sh", "migrate")
archive = asyncio.run(populate())
counts = rows(database_path())
assert all(n == 1 for n in counts.values()), counts
cli = [sys.executable, "-m", "releasetracker.cli"]
invoke(*cli, "audit-database")
invoke(*cli, "inspect-backup", str(archive))
restored = ROOT / "restored-fixture"
invoke(
    *cli,
    "restore-backup",
    str(archive),
    "--destination",
    str(restored),
    "--confirm-stopped",
)
assert (
    restored / "system-secrets.json"
).read_bytes() == system_secrets_path().read_bytes()
restored_counts = rows(restored / "releases.db")
assert restored_counts == {
    **counts,
    "sessions": 0,
    "pending_approvals": 0,
    "undelivered": 0,
}
report = {
    "source": counts,
    "restored": restored_counts,
    "paired_keys": True,
    "snapshot_decrypted": True,
}
report["shape_sha256"] = hashlib.sha256(
    json.dumps(report, sort_keys=True, separators=(",", ":")).encode()
).hexdigest()
# Per-run asset hashes live with the private fixture, not in a public test result.
checksums = {}
for path in (database_path(), system_secrets_path(), archive):
    with path.open("rb") as stream:
        checksums[path.name] = hashlib.file_digest(stream, "sha256").hexdigest()
(ROOT / "fixture-checksums.json").write_text(json.dumps(checksums, sort_keys=True))
print(json.dumps(report, sort_keys=True, indent=2))
