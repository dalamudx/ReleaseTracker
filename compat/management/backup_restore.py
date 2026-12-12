"""1.1.19 oracle for paired backup, ZIP interoperability, offline quarantine, and HTTP contract."""

import asyncio
from datetime import datetime, timezone
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess
import sys
import time

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest, User
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import backups as backups_router
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.instance_backup import (
    InstanceBackup,
    restore_to_new_directory,
    verify_archive,
)
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    root = Path("/replay")
    if len(sys.argv) > 1 and sys.argv[1] == "--verify-go-zip":
        tmp_zip = Path("/tmp/go_created.zip")
        shutil.copyfile(root / "go_created.zip", tmp_zip)
        await asyncio.to_thread(verify_archive, tmp_zip)
        print("1.1.19 verified Go ZIP cleanly")
        return

    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        capture_output=True,
        check=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        await store.set_setting("system.timezone", "Asia/Shanghai")
        await store.create_credential(
            Credential(name="oracle-cred", type="github", token=secrets.token_urlsafe(24))
        )
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        admin_pw = secrets.token_urlsafe(24)
        await store.update_user_password(admin.id, pwd_context.hash(admin_pw))
        _, admin_pair = await svc.login(LoginRequest(username="admin", password=admin_pw))

        viewer_pw = secrets.token_urlsafe(24)
        await store.create_user(
            User(
                username="viewer",
                email="viewer@example.invalid",
                password_hash=pwd_context.hash(viewer_pw),
            )
        )
        _, viewer_pair = await svc.login(LoginRequest(username="viewer", password=viewer_pw))

        db = await store._get_connection()
        now_iso = datetime.now(timezone.utc).replace(microsecond=0).isoformat()
        now_ts = time.time()

        await db.execute(
            "INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}',?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex','docker',1,'app',1,'immediate','{}',?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO notifiers(id,name,type,url,events,enabled,created_at,updated_at) VALUES(1,'n','webhook','https://example.test/h','[\"error\",\"new_release\"]',1,?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO aggregate_trackers(id,name,description,enabled,created_at,updated_at) VALUES(1,'app','App',1,?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,source_rank,enabled,created_at,updated_at) VALUES(11,1,'gh','github','{}',0,1,?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO oauth_states(state,provider_slug,code_verifier,nonce,flow_type,browser_binding_hash,expires_at) VALUES('st-1','p','cv','n','login','bbh',?)",
            (now_iso,),
        )
        await db.execute(
            "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until) VALUES(501,'deploy','rk1','dk1','ex','running','{}',0,0,1,0,?,?,'w1',9999999999),(502,'recover','rk2','dk2','ex','needs_attention','{}',0,1,0,0,?,?,'w1',9999999999)",
            (now_ts, now_ts, now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state) VALUES(501,1,'w1',?,NULL,'running')",
            (now_ts,),
        )
        await db.execute(
            "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(10,501,1,'t','fp','ik','eh','{}','approved','manual',?,?)",
            (now_ts, now_ts + 3600),
        )
        await db.execute(
            "INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(20,1,'1.0','1.1','running',?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state) VALUES(501,20,1,'s','{}','{}','{}',?,?,?,'waiting')",
            (now_ts, now_ts + 600, now_ts),
        )
        await db.execute(
            "INSERT INTO executor_snapshots(id,executor_id,snapshot_data,created_at,updated_at) VALUES(40,1,'{}',?,?)",
            (now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(40,1,20,?)",
            (now_iso,),
        )
        await db.execute(
            "INSERT INTO executor_desired_state(executor_id,desired_state_revision,desired_target,desired_target_fingerprint,pending,claimed_by,claimed_at,claim_until,last_completed_revision,created_at,updated_at) VALUES(1,'rev-5','{}','fp',1,'w1',?,?,'rev-2',?,?)",
            (now_iso, now_iso, now_iso, now_iso),
        )
        await db.execute(
            "INSERT INTO executor_notification_intents(run_id,final_result,payload,notify_health_result,status,attempts,available_at,created_at) VALUES(20,'success','{}',1,'pending',0,?,?)",
            (now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,attempts,due_at,expanded_at) VALUES(60,10,'executor_approval_required','{}',?,0,?,NULL)",
            (now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO repository_webhooks(id,tracker_source_id,provider,enabled,auth_mode,secret,config,source_identity,generation,created_at,updated_at) VALUES('wh-1',11,'github',1,'hmac','s','{}','gh:app',1,?,?)",
            (now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO webhook_deliveries(id,webhook_id,delivery_key,payload_hash,summary,state,received_at) VALUES(1,'wh-1','dk','ph','{}','accepted',?)",
            (now_ts,),
        )
        await db.execute(
            "INSERT INTO source_refresh_requests(delivery_id,tracker_source_id,webhook_generation,source_identity,state,due_at) VALUES(1,11,1,'gh:app','pending',?)",
            (now_ts,),
        )
        await db.execute(
            "INSERT INTO release_notification_outbox(notifier_id,event,dedupe_key,release,status,attempts,available_at,created_at) VALUES(1,'new_release','dk-rel','{}','pending',0,?,?)",
            (now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,status,attempts,available_at,created_at) VALUES(20,1,'executor_run_success','success','{}','sending',1,?,?)",
            (now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO deployment_admission_notification_outbox(admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at) VALUES(60,1,'executor_approval_required','{}','pending',0,?,?)",
            (now_ts, now_ts),
        )
        await db.commit()

        # Copy initial DB+keys to /replay BEFORE creating backup status settings.
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        # Create real 1.1.19 ZIP archive and verify 1.1.19 offline restore counts.
        backup_svc = InstanceBackup(store, keys)
        archive_path = await backup_svc.create(retain=7)
        shutil.copyfile(archive_path, root / archive_path.name)

        restored_dir = Path("/tmp/py-restored")
        await asyncio.to_thread(restore_to_new_directory, archive_path, restored_dir)
        summary = {}
        with sqlite3.connect(restored_dir / "releases.db") as rdb:
            queries = {
                "sessions": "SELECT COUNT(*) FROM sessions",
                "oauth_states": "SELECT COUNT(*) FROM oauth_states",
                "cancelled_deploy": "SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='cancelled' AND error_code='restore_review_required'",
                "cancelled_plans": "SELECT COUNT(*) FROM deployment_plans WHERE state='cancelled'",
                "superseded_obs": "SELECT COUNT(*) FROM deployment_observations WHERE state='completed' AND outcome='superseded'",
                "failed_runs": "SELECT COUNT(*) FROM executor_run_history WHERE status='failed'",
                "interrupted_attempts": "SELECT COUNT(*) FROM task_attempts WHERE state='interrupted' AND error_code='restore_review_required'",
                "snapshot_claims": "SELECT COUNT(*) FROM executor_snapshot_claims",
                "desired_pending": "SELECT COUNT(*) FROM executor_desired_state WHERE pending=1",
                "expanded_intents": "SELECT COUNT(*) FROM executor_notification_intents WHERE status='expanded'",
                "expanded_admissions": "SELECT COUNT(*) FROM deployment_admission_events WHERE expanded_at IS NOT NULL",
                "ignored_refresh": "SELECT COUNT(*) FROM source_refresh_requests WHERE state='ignored'",
                "discarded_rel_outbox": "SELECT COUNT(*) FROM release_notification_outbox WHERE status='discarded'",
                "discarded_exe_outbox": "SELECT COUNT(*) FROM executor_notification_outbox WHERE status='discarded'",
                "discarded_adm_outbox": "SELECT COUNT(*) FROM deployment_admission_notification_outbox WHERE status='discarded'",
                "review_required": "SELECT COUNT(*) FROM settings WHERE key='restore.review_required'",
            }
            for k, qsql in queries.items():
                summary[k] = rdb.execute(qsql).fetchone()[0]

        app = FastAPI()
        app.include_router(backups_router.status_router)
        app.include_router(backups_router.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        app.state.instance_backup = backup_svc
        app.state.online_restore = None

        admin_h = {"Authorization": "Bearer " + admin_pair.access_token}
        viewer_h = {"Authorization": "Bearer " + viewer_pair.access_token}
        cases = []

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, client=("198.51.100.9", 44444)),
            base_url="http://fixture",
        ) as client:

            async def rec(name, method, path, auth="admin", body=None):
                headers = admin_h if auth == "admin" else (viewer_h if auth == "viewer" else {})
                actual_path = path.replace("__ONLY_ARCHIVE__", archive_path.name)
                actual_body = (
                    {
                        k: (v.replace("__ONLY_ARCHIVE__", archive_path.name) if isinstance(v, str) else v)
                        for k, v in body.items()
                    }
                    if isinstance(body, dict)
                    else body
                )
                res = await client.request(method, actual_path, headers=headers, json=actual_body)
                detail = ""
                try:
                    data = res.json()
                    if isinstance(data, dict) and isinstance(data.get("detail"), str):
                        detail = data["detail"]
                except Exception:
                    pass
                cases.append(
                    dict(
                        name=name,
                        method=method,
                        path=path,
                        auth=auth,
                        req=body,
                        code=res.status_code,
                        detail=detail,
                    )
                )

            await rec("list-anon-401", "GET", "/api/backups", auth="none")
            await rec("list-viewer-403", "GET", "/api/backups", auth="viewer")
            await rec("list-admin-200", "GET", "/api/backups")
            await rec("create-unconfirmed-400", "POST", "/api/backups", body={"include_secrets_confirmed": False})
            await rec("delete-mismatch-400", "DELETE", "/api/backups/__ONLY_ARCHIVE__", body={"confirm_name": "wrong.zip"})
            await rec("delete-last-409", "DELETE", "/api/backups/__ONLY_ARCHIVE__", body={"confirm_name": "__ONLY_ARCHIVE__"})
            await rec("delete-missing-404", "DELETE", "/api/backups/releasetracker-1700000000000000000-deadbeef.zip", body={"confirm_name": "releasetracker-1700000000000000000-deadbeef.zip"})
            await rec("download-missing-404", "GET", "/api/backups/not-valid.zip/download")
            await rec("download-ok-200", "GET", "/api/backups/__ONLY_ARCHIVE__/download")
            await rec("restore-plan-unavailable-503", "POST", "/api/backups/__ONLY_ARCHIVE__/restore-plan")
            await rec("restore-review-unconfirmed-400", "POST", "/api/backups/restore-review", body={"reviewed": False})

        (root / "backup_meta.json").write_text(
            json.dumps(
                dict(
                    admin_token=admin_pair.access_token,
                    viewer_token=viewer_pair.access_token,
                    legacy_zip=archive_path.name,
                    restored_summary=summary,
                    cases=cases,
                ),
                ensure_ascii=False,
            )
        )
    finally:
        await store.close()


asyncio.run(main())
