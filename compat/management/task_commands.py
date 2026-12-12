"""Released cancellation/retry controls; synthetic failed states, no worker or upstream I/O."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import subprocess
from types import SimpleNamespace

import httpx
from fastapi import FastAPI
from releasetracker.models import (
    AggregateTracker,
    TrackerSource,
    Credential,
    LoginRequest,
)
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import tasks
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.fetch_tasks import FetchTasks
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
            "INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'unused','docker','{}','2026-01-01','2026-01-01')"
        )
        await db.execute(
            "INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture','immediate','{}','2026-01-01','2026-01-01')"
        )
        for id, state in enumerate(
            [
                "queued",
                "retry_wait",
                "running",
                "succeeded",
                "failed",
                "needs_attention",
                "cancelled",
                "queued",
                "queued",
            ],
            1,
        ):
            await db.execute(
                "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(?,'fetch',?,?,'fixture',?,'{}',3,0,?,0,0,0)",
                (id, f"fixture:{id}", f"fixture:{id}", state, int(id == 8)),
            )
        await db.execute(
            "UPDATE tasks SET kind='deploy',payload='{\"executor_id\":1}' WHERE id=8"
        )
        for index, state in enumerate(
            ["pending", "approved", "blocked", "applied", "superseded", "cancelled"], 1
        ):
            await db.execute(
                "INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(?,8,1,'fixture','fixture','fixture','fixture','{}',?,'unmanaged',0,20000)",
                (index, state),
            )
        await db.commit()
        original_enqueue = store.tasks.enqueue

        async def fixed_enqueue(**kwargs):
            return await original_enqueue(**kwargs, now=10000.0)

        store.tasks.enqueue = fixed_enqueue
        await store.create_aggregate_tracker(
            AggregateTracker(
                name="retry-fixture",
                sources=[
                    TrackerSource(
                        source_key="A",
                        source_type="github",
                        source_config={"repo": "org/A"},
                    ),
                    TrackerSource(
                        source_key="B",
                        source_type="github",
                        source_rank=1,
                        source_config={"repo": "org/B"},
                    ),
                ],
            )
        )
        tracker = await store.get_aggregate_tracker("retry-fixture")
        fetches = FetchTasks(store, None)
        failed = await fetches.enqueue(
            "retry-fixture",
            source_ids={tracker.sources[0].id},
            trigger_mode="scheduled",
            priority_aliases=["v1"],
            initial_attempts=4,
            max_retries=9,
        )
        assert failed["task_id"] == 10
        await db.execute("UPDATE tasks SET state='failed' WHERE id=10")
        await db.execute("UPDATE tasks SET kind='deploy',attempts=1 WHERE id=6")
        await db.execute("UPDATE tasks SET kind='recover',owner='private-owner' WHERE id=3")
        await db.execute("INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(1,1,'2026-01-01','health_checking','2026-01-01')")
        await db.execute("INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(3,1,1,'*','{}','{}','{}',1,20000,2)")
        await db.execute("INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state,result) VALUES(10,1,'private-owner',2,3,'failed','{\"known\":true}')")
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        original_cancel = store.tasks.cancel

        async def fixed_cancel(task_id):
            return await original_cancel(task_id, now=10000.0)

        store.tasks.cancel = fixed_cancel
        app = FastAPI()
        app.include_router(tasks.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        app.state.fetch_tasks = fetches
        cases = []
        sequence = [
            ("1", "unauthenticated", "cancel", 401, ""),
            ("1", "no-csrf", "cancel", 403, ""),
        ]
        sequence.extend(
            (str(id), "bearer", "cancel", code, "")
            for id, code in enumerate([200, 200, 409, 409, 409, 409, 409, 200], 1)
        )
        sequence.extend(
            [
                (id, "bearer", "cancel", code, "")
                for id, code in [("1", 409), ("999", 409), ("bad", 422)]
            ]
        )
        sequence.extend(
            [
                ("10", "unauthenticated", "retry", 401, ""),
                ("10", "no-csrf", "retry", 403, ""),
                ("999", "bearer", "retry", 409, ""),
                ("8", "bearer", "retry", 409, ""),
                ("3", "bearer", "retry", 409, ""),
                ("10", "bearer", "retry", 202, ""),
                ("10", "bearer", "retry", 202, ""),
                (
                    "10",
                    "edited",
                    "retry",
                    202,
                    "UPDATE aggregate_trackers SET description='changed' WHERE name='retry-fixture'",
                ),
                (
                    "10",
                    "disabled-source",
                    "retry",
                    409,
                    "UPDATE aggregate_tracker_sources SET enabled=0 WHERE source_key='A'",
                ),
                (
                    "10",
                    "disabled-tracker",
                    "retry",
                    409,
                    "UPDATE aggregate_tracker_sources SET enabled=1; UPDATE aggregate_trackers SET enabled=0 WHERE name='retry-fixture'",
                ),
                (
                    "10",
                    "missing-source",
                    "retry",
                    409,
                    "UPDATE aggregate_trackers SET enabled=1; DELETE FROM aggregate_tracker_sources WHERE source_key='A'",
                ),
                (
                    "10",
                    "missing-tracker",
                    "retry",
                    409,
                    "DELETE FROM aggregate_trackers WHERE name='retry-fixture'",
                ),
                ("bad", "bearer", "retry", 422, ""),
                ("9", "revoked", "cancel", 401, ""),
                ("10", "revoked", "retry", 401, ""),
            ]
        )
        tasks.time = SimpleNamespace(time=lambda: 10000.0)
        baseline = [
            ("4", "unauthenticated", "baseline/recheck", 401, ""),
            ("4", "no-csrf", "baseline/recheck", 403, ""),
            ("999", "bearer", "baseline/recheck", 404, ""),
            ("bad", "bearer", "baseline/recheck", 422, ""),
            ("4", "bearer", "baseline/recheck", 409, ""),
        ]
        for kind, state, status, expected in [
            ("deploy", "succeeded", "pending", 200),
            ("deploy", "succeeded", "pending", 200),
            ("deploy", "skipped", "review_required", 200),
            ("deploy", "succeeded", "needs_attention", 200),
            ("deploy", "succeeded", "verified", 409),
            ("deploy", "failed", "pending", 409),
            ("deploy", "queued", "pending", 409),
            ("deploy", "running", "pending", 409),
            ("recover", "succeeded", "pending", 409),
            ("deploy", "succeeded", None, 409),
            ("deploy", "succeeded", "pending", 200),
        ]:
            result = json.dumps(
                dict(
                    baseline_status=status,
                    baseline_attempts=7,
                    mutation_started=True,
                    receipt={"keep": "private-receipt"},
                )
            )
            mutation = f"UPDATE tasks SET kind='{kind}',state='{state}',result='{result}' WHERE id=4"
            baseline.append(("4", "bearer", "baseline/recheck", expected, mutation))
        sequence[-2:-2] = baseline
        sequence.append(("4", "revoked", "baseline/recheck", 401, ""))
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://fixture",
            headers={"Authorization": "Bearer " + token.access_token},
        ) as client:
            details = []
            for task_id in [1, 3, 6, 8, 10, -1, 999, 'x', '1.0']:
                path = f'/api/tasks/{task_id}'
                response = await client.get(path)
                details.append(dict(url=path, code=response.status_code, body=response.json()))
            assert details[3]['body']['blockers'] == [
                dict(task_id=3, target_label='fixture', reason='readiness'),
                dict(task_id=6, target_label='fixture', reason='mutation'),
            ]
            assert details[4]['body']['attempt_history'][0]['result'] == {'known': True}
            assert 'private-owner' not in json.dumps(details)
            (root / 'task-detail.json').write_text(json.dumps(details))
            for id, mode, action, expected, mutation in sequence:
                if mutation:
                    await db.executescript(mutation)
                    await db.commit()
                if mode == "revoked":
                    await db.execute("DELETE FROM sessions")
                    await db.commit()
                path = f"/api/tasks/{id}/{action}"
                request = client.build_request("POST", path)
                if mode in {"unauthenticated", "no-csrf"}:
                    del request.headers["Authorization"]
                if mode == "no-csrf":
                    request.headers["Cookie"] = (
                        "releasetracker-access=" + token.access_token
                    )
                response = await client.send(request)
                rows = await (
                    await db.execute(
                        "SELECT id,state,approval_pending,updated_at,attempts,max_retries FROM tasks ORDER BY id"
                    )
                ).fetchall()
                plans = await (
                    await db.execute(
                        "SELECT id,state FROM deployment_plans ORDER BY id"
                    )
                ).fetchall()
                payloads = {
                    str(row[0]): json.loads(row[1])
                    for row in await (
                        await db.execute(
                            "SELECT id,payload FROM tasks WHERE id>=10 ORDER BY id"
                        )
                    ).fetchall()
                }
                triggers = (
                    await (
                        await db.execute("SELECT count(*) FROM task_triggers")
                    ).fetchone()
                )[0]
                cases.append(
                    dict(
                        url=path,
                        mode=mode,
                        code=response.status_code,
                        body=response.json(),
                        tasks=[list(r) for r in rows],
                        plans=[list(r) for r in plans],
                        payloads=payloads,
                        results={
                            str(r[0]): json.loads(r[1] or "{}")
                            for r in await (
                                await db.execute(
                                    "SELECT id,result FROM tasks ORDER BY id"
                                )
                            ).fetchall()
                        },
                        triggers=triggers,
                        sql=mutation,
                    )
                )
                assert response.status_code == expected, (
                    path,
                    mode,
                    response.status_code,
                    response.text,
                )
        assert len(cases) == 45
        (root / "task-commands.json").write_text(json.dumps(cases))
        print(
            f"{len(cases)} released task command responses, states, payloads and trigger counts; no worker"
        )
    finally:
        await store.close()


asyncio.run(main())
