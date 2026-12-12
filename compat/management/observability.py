"""1.1.19 oracle for health, dashboard stats, metrics scrape token, /metrics, tasks list/clear."""

import asyncio
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess
import time

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest, User
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import (
    metrics as metrics_router,
    releases as releases_router,
    settings as settings_router,
    system as system_router,
    tasks as tasks_router,
)
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    root = Path("/replay")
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
            Credential(name="pair-proof", type="github", token=secrets.token_urlsafe(24))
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
        now_utc = datetime.now(timezone.utc).replace(microsecond=0)
        now_ts = time.time()

        gh_cfg = json.dumps({
            "repo": "acme/app",
            "release_channels": [
                {"release_channel_key": "stable", "name": "stable", "type": "release", "enabled": True, "include_pattern": "^v[0-9]+\\."},
                {"release_channel_key": "beta", "name": "beta", "type": "prerelease", "enabled": True, "include_pattern": ".*-rc\\."},
            ],
        })
        ctr_cfg = json.dumps({"image": "nginx", "registry": "docker.io"})
        await db.execute(
            "INSERT INTO aggregate_trackers(id,name,description,enabled,created_at,updated_at) VALUES(1,'app','App',1,?,?),(2,'web','Web',1,?,?)",
            (now_utc.isoformat(), now_utc.isoformat(), now_utc.isoformat(), now_utc.isoformat()),
        )
        await db.execute(
            "INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,source_rank,enabled,created_at,updated_at) VALUES(11,1,'gh','github',?,0,1,?,?),(12,2,'ctr','container',?,0,1,?,?)",
            (gh_cfg, now_utc.isoformat(), now_utc.isoformat(), ctr_cfg, now_utc.isoformat(), now_utc.isoformat()),
        )

        r1_pub = (now_utc - timedelta(hours=2)).isoformat()
        r2_pub = (now_utc - timedelta(days=2)).isoformat()
        r3_pub = (now_utc - timedelta(days=10)).isoformat()
        old_created = (now_utc - timedelta(days=3)).isoformat()
        new_created = (now_utc - timedelta(hours=1)).isoformat()

        recent_iso = (datetime.now() - timedelta(hours=1)).isoformat()
        old_iso = (datetime.now() - timedelta(days=3)).isoformat()
        await db.execute(
            "INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,finished_at,created_at) VALUES(1,11,'manual','success',?,?,?),(2,11,'scheduled','partial',?,?,?),(3,12,'manual','failed',?,?,?),(4,12,'scheduled','success',?,?,?)",
            (recent_iso, recent_iso, recent_iso, recent_iso, recent_iso, recent_iso, recent_iso, recent_iso, recent_iso, old_iso, old_iso, old_iso),
        )
        await db.execute(
            """INSERT INTO source_release_history
            (id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,identity_key,immutable_key,version,tag_name,name,published_at,url,prerelease,body,raw_payload,first_observed_at,created_at)
            VALUES
            (101,11,1,'github','v1.2.0','v1.2.0','v1.2.0','1.2.0','v1.2.0','v1.2.0',?,'https://example.test/1',0,'notes','{}',?,?),
            (102,11,1,'github','v1.3.0-rc.1','v1.3.0-rc.1','v1.3.0-rc.1','1.3.0-rc.1','v1.3.0-rc.1','v1.3.0-rc.1',?,'https://example.test/2',1,'notes','{}',?,?),
            (103,11,1,'github','v1.0.0','v1.0.0','v1.0.0','1.0.0','v1.0.0','v1.0.0',?,'https://example.test/3',0,'notes','{"channel_name":"lts"}',?,?),
            (104,12,3,'container','1.25@sha256:aaa','1.25@sha256:aaa','1.25@sha256:aaa','1.25','1.25','1.25',NULL,'',0,'','{}',?,?)""",
            (r1_pub, new_created, new_created, r2_pub, old_created, old_created, r3_pub, old_created, old_created, new_created, new_created),
        )
        await db.execute(
            """INSERT INTO tracker_release_history
            (id,aggregate_tracker_id,identity_key,immutable_key,version,primary_source_release_history_id,created_at)
            VALUES
            (201,1,'v1.2.0','v1.2.0','1.2.0',101,?),
            (202,1,'v1.3.0-rc.1','v1.3.0-rc.1','1.3.0-rc.1',102,?),
            (203,1,'v1.0.0','v1.0.0','1.0.0',103,?),
            (204,2,'1.25@sha256:aaa','1.25@sha256:aaa','1.25',104,?)""",
            (new_created, old_created, old_created, new_created),
        )
        await db.execute(
            """INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until,error_code,message)
            VALUES
            (301,'fetch','rk1','dk1','app','queued','{"tracker_id":1,"secret":"secret-payload-leak"}',0,0,0,0,?,?, 'oracle-priv-owner',999,NULL,NULL),
            (302,'deploy','rk2','dk2','app-deploy','succeeded','{"executor_id":1,"secret":"secret-payload-leak"}',0,1,0,0,?,?, NULL,NULL,NULL,'done'),
            (303,'deploy','rk3','dk3','app-deploy','failed','{"executor_id":1}',0,1,0,0,?,?, NULL,NULL,'upstream_timeout','timed out'),
            (304,'deploy','rk4','dk4','app-deploy','queued','{"executor_id":1}',0,0,1,0,?,?, NULL,NULL,NULL,NULL),
            (305,'recover','rk5','dk5','app-rec','needs_attention','{"executor_id":1,"snapshot_id":9}',0,1,0,0,?,?, NULL,NULL,'private_err_bucket_test','oops')""",
            (now_ts - 120, now_ts - 120, now_ts - 90, now_ts - 80, now_ts - 70, now_ts - 60, now_ts - 50, now_ts - 50, now_ts - 40, now_ts - 40),
        )
        await db.execute(
            """INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state,error_code,message)
            VALUES
            (302,1,'oracle-priv-owner',?,?,'succeeded',NULL,NULL),
            (303,1,'oracle-priv-owner',?,?,'failed','upstream_timeout','timeout'),
            (305,1,'oracle-priv-owner',?,?,'failed','private_err_bucket_test','priv')""",
            (now_ts - 90, now_ts - 85, now_ts - 70, now_ts - 62, now_ts - 45, now_ts - 42),
        )

        await db.execute(
            "INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}',?,?)",
            (now_utc.isoformat(), now_utc.isoformat()),
        )
        await db.execute(
            "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex','docker',1,'app',1,'immediate','{}',?,?)",
            (now_utc.isoformat(), now_utc.isoformat()),
        )
        await db.execute(
            "INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(1,1,'1.0','1.2','success',?,?)",
            (now_utc.isoformat(), now_utc.isoformat()),
        )
        await db.execute(
            "INSERT INTO notifiers(id,name,type,url,events,enabled,created_at,updated_at) VALUES(1,'n','webhook','https://example.test/h','[\"new_release\"]',1,?,?)",
            (now_utc.isoformat(), now_utc.isoformat()),
        )
        await db.execute(
            "INSERT INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,status,attempts,available_at,created_at) VALUES(1,1,'executor_run_success','success','{}','pending',0,?,?)",
            (now_ts, now_ts - 35),
        )
        await db.execute(
            "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(1,304,1,'t','fp','ik','eh','{}','pending','manual',?,?)",
            (now_ts, now_ts + 3600),
        )
        await db.execute(
            "INSERT INTO deployment_admission_events(id,plan_id,event,payload,created_at,attempts,due_at,expanded_at) VALUES(1,1,'executor_approval_required','{}',?,0,?,?)",
            (now_ts, now_ts, now_ts),
        )
        await db.execute(
            "INSERT INTO deployment_admission_notification_outbox(admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at) VALUES(1,1,'executor_approval_required','{}','sending',1,?,?)",
            (now_ts + 60, now_ts - 20),
        )
        await db.commit()

        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        app = FastAPI()
        app.include_router(system_router.router)
        app.include_router(releases_router.router)
        app.include_router(settings_router.router)
        app.include_router(metrics_router.router)
        app.include_router(tasks_router.router)
        app.state.storage = store
        app.state.system_key_manager = keys

        scrape_token = "oracle-scrape-token-1234567890abcdef"
        admin_h = {"Authorization": "Bearer " + admin_pair.access_token}
        viewer_h = {"Authorization": "Bearer " + viewer_pair.access_token}
        metrics_h = {"Authorization": "Bearer " + scrape_token}
        bad_metrics_h = {"Authorization": "Bearer wrong-metrics-token-99999999"}
        cases = []
        oracle_now = time.time()

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, client=("198.51.100.9", 44444)),
            base_url="http://fixture",
        ) as client:

            async def rec(name, method, path, auth="admin", body=None, check_headers=()):
                headers = {}
                if auth == "admin":
                    headers = admin_h
                elif auth == "viewer":
                    headers = viewer_h
                elif auth == "metrics":
                    headers = metrics_h
                elif auth == "bad-metrics":
                    headers = bad_metrics_h
                res = await client.request(method, path, headers=headers, json=body)
                hdrs = {k: res.headers.get(k, "") for k in check_headers}
                text = res.text
                try:
                    data = res.json()
                except Exception:
                    data = None
                cases.append(
                    dict(
                        name=name,
                        method=method,
                        path=path,
                        auth=auth,
                        req=body,
                        code=res.status_code,
                        headers=hdrs,
                        body=data,
                        text=text if name == "metrics-ok-200" else "",
                    )
                )
                return res, data

            await rec("health-live-200", "GET", "/api/health/live", auth="none")
            await rec("health-ready-200", "GET", "/api/health/ready", auth="none")
            await rec("stats-anon-401", "GET", "/api/stats", auth="none")
            await rec("stats-viewer-403", "GET", "/api/stats", auth="viewer")
            await rec("stats-admin-200", "GET", "/api/stats")

            await rec("metrics-disabled-404", "GET", "/metrics", auth="none")
            await rec("token-get-disabled", "GET", "/api/settings/metrics-token", check_headers=("Cache-Control",))
            await rec("token-put-short-400", "PUT", "/api/settings/metrics-token", body={"token": "too-short"})
            await rec("token-put-set-200", "PUT", "/api/settings/metrics-token", body={"token": scrape_token})
            await rec("token-get-enabled", "GET", "/api/settings/metrics-token", check_headers=("Cache-Control",))

            await rec("metrics-no-auth-401", "GET", "/metrics", auth="none", check_headers=("WWW-Authenticate",))
            await rec("metrics-bad-auth-401", "GET", "/metrics", auth="bad-metrics", check_headers=("WWW-Authenticate",))
            oracle_now = time.time()
            await rec(
                "metrics-ok-200",
                "GET",
                "/metrics",
                auth="metrics",
                check_headers=("Content-Type", "Cache-Control"),
            )

            await rec(
                "tasks-page-total",
                "GET",
                "/api/tasks?include_total=true&limit=2&offset=0",
                check_headers=("X-Total-Count",),
            )
            await rec("tasks-cursor-before", "GET", "/api/tasks?limit=3&before=304")
            await rec(
                "tasks-clear-partial",
                "POST",
                "/api/tasks/clear",
                body={"read_tasks": [{"id": 302, "updated_at": now_ts}, {"id": 304, "updated_at": now_ts}]},
            )
            await rec("tasks-clear-rest", "POST", "/api/tasks/clear")
            await rec("tasks-after-clear", "GET", "/api/tasks?include_total=true", check_headers=("X-Total-Count",))

            await rec("token-revoke-200", "PUT", "/api/settings/metrics-token", body={"token": ""})
            await rec("metrics-revoked-404", "GET", "/metrics", auth="metrics")

        (root / "observability_meta.json").write_text(
            json.dumps(
                dict(
                    admin_token=admin_pair.access_token,
                    viewer_token=viewer_pair.access_token,
                    scrape_token=scrape_token,
                    oracle_now=oracle_now,
                    cases=cases,
                ),
                ensure_ascii=False,
            )
        )
    finally:
        await store.close()


asyncio.run(main())
