"""Released observer consumes a Go handoff. A deterministic probe replaces only the remote read."""

import asyncio, json
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.services.deployment_readiness import DeploymentReadiness


async def main():
    assert database_path().is_file() and system_secrets_path().is_file()
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        db = await store._get_connection()
        read = lambda: db.execute("SELECT * FROM deployment_observations")
        row = dict(await (await read()).fetchone())
        ts = row["started_at"]
        run = row["run_id"]
        task = row["task_id"]
        assert await store.tasks.recover(startup=True) == 0
        assert (await store.get_executor_run(run)).status == "health_checking"
        assert (await store.tasks.get(task))["owner"] is None
        calls = []

        async def probe(_storage, _scheduler, executor, verification):
            assert (
                executor.name == "demo"
                and verification["baseline"]["target"] == "fixture-before"
                and verification["target"]["capture_error"]
                and verification["pull_grace_seconds"] == 42
            )
            calls.append(executor.id)
            return {
                "outcome": "pending",
                "services": [],
                "message": "Fixture still converging",
            }

        observer = DeploymentReadiness(
            store, None, None, probe=probe, clock=lambda: ts + 2
        )
        await observer._observe(row)
        after = dict(await (await read()).fetchone())
        assert (
            calls == [row["executor_id"]]
            and after["state"] == "waiting"
            and after["due_at"] > ts + 2
        )
        status = (await store.tasks.get(task))["result"]
        assert (
            status["mutation_started"]
            and status["mutation_complete"]
            and status["health_check"]["outcome"] == "pending"
        )
        assert await store.tasks.claim("deploy") is None
        assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        print(
            "1.1.19 resumed Go observation and recorded a pending probe without reclaiming deployment"
        )
        await compare_transitions(store, db, row)
        await compare_finalization(store, db, row)
        await compare_recheck(store, db, row)
        await compare_recheck_settlements(store)
        await compare_health_profiles(store)
    finally:
        await store.close()


async def compare_transitions(store, db, original):
    from unittest.mock import AsyncMock
    from copy import deepcopy

    vectors = []
    for label, mode, elapsed, prior_state, sample, stable, pod, initial in [
        ("pending", "container", 2, {}, {"outcome": "pending"}, None, None, False),
        ("transient", "container", 2, {}, None, None, None, False),
        ("stabilizing", "container", 6, {}, {"outcome": "healthy"}, None, None, False),
        (
            "stable",
            "container",
            16,
            {},
            {"outcome": "healthy", "services": [{"method": "runtime_state"}]},
            3,
            None,
            False,
        ),
        (
            "pod-changed",
            "kubernetes_workload",
            16,
            {},
            {"outcome": "healthy", "pod_stability": ["new"]},
            3,
            ["old"],
            False,
        ),
        ("failed", "container", 2, {}, {"outcome": "unhealthy"}, None, None, False),
        ("expired", "container", 20, {"outcome": "pending"}, None, None, None, False),
        (
            "expired-unknown",
            "container",
            25,
            {"outcome": "unknown"},
            None,
            None,
            None,
            False,
        ),
        (
            "fresh-pull",
            "kubernetes_workload",
            20,
            {"outcome": "pending", "retryable_pull": True},
            {"outcome": "pending", "retryable_pull": True},
            None,
            None,
            False,
        ),
        (
            "no-longer-pulling",
            "kubernetes_workload",
            20,
            {"outcome": "pending", "retryable_pull": True},
            {"outcome": "pending"},
            None,
            None,
            False,
        ),
        (
            "recovered-at-deadline",
            "kubernetes_workload",
            21,
            {"outcome": "pending", "retryable_pull": True},
            {"outcome": "healthy"},
            None,
            None,
            False,
        ),
        (
            "grace-exhausted",
            "kubernetes_workload",
            62,
            {"outcome": "pending", "retryable_pull": True},
            {"outcome": "pending", "retryable_pull": True},
            None,
            None,
            True,
        ),
        (
            "no-container-grace",
            "container",
            20,
            {"outcome": "pending", "retryable_pull": True},
            None,
            None,
            None,
            False,
        ),
        (
            "pull-probe-failed",
            "kubernetes_workload",
            20,
            {"outcome": "pending", "retryable_pull": True},
            None,
            None,
            None,
            False,
        ),
    ]:
        row = dict(original)
        cfg = json.loads(row["executor_config"])
        verification = json.loads(row["verification"])
        row.update(
            started_at=1000,
            deadline=1062 if initial else 1020,
            stable_since=1000 + stable if stable is not None else None,
            result=json.dumps(prior_state),
        )
        at = 1000 + elapsed
        if mode == "kubernetes_workload":
            cfg.update(
                runtime_type="kubernetes",
                service_bindings=[
                    {
                        "service": "web",
                        "tracker_source_id": 10,
                        "channel_name": "stable",
                    }
                ],
                target_ref={
                    "mode": mode,
                    "kind": "Deployment",
                    "namespace": "test",
                    "name": "fixture",
                },
            )
        if initial:
            verification["initial_deadline"] = 1020
        if pod is not None:
            verification["pod_stability"] = pod
        row.update(
            executor_config=json.dumps(cfg), verification=json.dumps(verification)
        )
        await db.execute(
            "UPDATE deployment_observations SET state='waiting',result=?,started_at=?,deadline=?,stable_since=?,executor_config=?,verification=? WHERE task_id=?",
            (
                row["result"],
                row["started_at"],
                row["deadline"],
                row["stable_since"],
                row["executor_config"],
                row["verification"],
                row["task_id"],
            ),
        )
        await db.commit()
        calls = 0

        async def probe(*_):
            nonlocal calls
            calls += 1
            if sample is None:
                raise RuntimeError("private fixture error")
            return deepcopy(sample) | {"services": sample.get("services", [])}

        observer = DeploymentReadiness(store, None, None, probe=probe, clock=lambda: at)
        observer._finalize = AsyncMock()
        await observer._observe(row)
        res = dict(
            await (
                await db.execute(
                    "SELECT * FROM deployment_observations WHERE task_id=?",
                    (row["task_id"],),
                )
            ).fetchone()
        )
        vectors.append(
            dict(
                label=label,
                at=at,
                calls=calls,
                sample=sample,
                observation=dict(
                    Executor=cfg,
                    Previous=prior_state,
                    Verification=verification,
                    Started=1000,
                    Deadline=row["deadline"],
                    Stable=row["stable_since"],
                ),
                decision=dict(
                    Result=json.loads(res["result"]),
                    State=res["state"],
                    Outcome=res["outcome"],
                    Verification=json.loads(res["verification"]),
                    Stable=res["stable_since"],
                    Due=res["due_at"],
                    Deadline=res["deadline"],
                ),
            )
        )
        assert observer._finalize.await_count == int(res["state"] == "finalizing")
    (database_path().parent / "readiness-steps.json").write_text(json.dumps(vectors))
    print(
        f"{len(vectors)} released readiness transitions; remote probes synthetic, finalization tested separately"
    )


async def compare_finalization(store, db, original):
    from datetime import datetime
    from types import SimpleNamespace, MethodType
    from releasetracker.executor_scheduler import ExecutorScheduler
    from releasetracker.config import ExecutorConfig

    root = database_path().parent
    cases = []
    task = original["task_id"]
    run = original["run_id"]
    finish = int(original["started_at"]) + 620
    host = SimpleNamespace(
        storage=store,
        _system_timezone="UTC",
        _now_provider=lambda: datetime.fromtimestamp(finish),
        deploy_tasks=None,
    )
    host._finalize_run = MethodType(ExecutorScheduler._finalize_run, host)
    observer = DeploymentReadiness(store, host, None, clock=lambda: finish)
    for i, (outcome, policy) in enumerate(
        [
            ("healthy", "mark_failed"),
            ("unhealthy", "mark_failed"),
            ("unknown", "mark_failed"),
            ("timeout", "mark_degraded"),
            ("unsupported", "mark_failed"),
            ("superseded", "mark_failed"),
        ]
    ):
        cfg = json.loads(original["executor_config"])
        cfg["health_check"].update(failure_policy=policy, notify_result=True)
        if policy == "mark_degraded":
            cfg["health_check"].update(
                strategy="runtime_native",
                attempt_timeout_seconds=5,
                interval_seconds=5,
                probe_window_seconds=30,
            )
        ex = ExecutorConfig.model_validate(cfg)
        diag = {
            "services": [
                {
                    "service": "web",
                    "status": "success",
                    "from_version": "Bearer fixture-secret",
                    "to_version": "2.0",
                    "method": "runtime_native",
                }
            ]
        }
        final = dict(
            status="success",
            message="Update submitted",
            last_error=None,
            from_version="1.0",
            to_version="2.0",
            diagnostics=diag,
        )
        sample = dict(
            outcome=outcome,
            strategy="runtime_native",
            performed=True,
            services=[
                {
                    "service": "https://fixture.invalid/secret",
                    "status": outcome,
                    "method": "runtime_state",
                    "error": "fixture-secret",
                }
            ],
            message="Fixture result",
            elapsed_seconds=12.5,
            duration_seconds=12.5,
        )
        await db.execute("DELETE FROM executor_notification_intents")
        await db.execute(
            "UPDATE tasks SET state='running',result=json_object('phase','health_checking','run_id',?,'mutation_started',json('true'),'mutation_complete',json('true'),'health_check',json(?)),message=NULL,error_code=NULL WHERE id=?",
            (run, json.dumps(sample), task),
        )
        await db.execute(
            "UPDATE task_attempts SET state='running',finished_at=NULL WHERE task_id=?",
            (task,),
        )
        await db.execute(
            "UPDATE executor_run_history SET status='health_checking',finished_at=NULL WHERE id=?",
            (run,),
        )
        await db.execute(
            "UPDATE deployment_observations SET state='finalizing',outcome=?,result=?,executor_config=?,finalization=?,finished_at=NULL WHERE task_id=?",
            (outcome, json.dumps(sample), json.dumps(cfg), json.dumps(final), task),
        )
        await db.commit()
        await db.execute("VACUUM INTO ?", (str(root / f"final-{i}.db"),))
        row = dict(
            await (
                await db.execute(
                    "SELECT * FROM deployment_observations WHERE task_id=?", (task,)
                )
            ).fetchone()
        )
        await observer._finalize(row, ex, sample)
        expected = {}
        queries = {
            "task": (
                "SELECT state,error_code,message,result FROM tasks WHERE id=?",
                task,
            ),
            "attempt": ("SELECT state,result FROM task_attempts WHERE task_id=?", task),
            "run": (
                "SELECT status,message,from_version,to_version,diagnostics FROM executor_run_history WHERE id=?",
                run,
            ),
            "executor": (
                "SELECT last_result,last_error,last_version FROM executor_status WHERE executor_id=?",
                ex.id,
            ),
            "observation": (
                "SELECT state,outcome FROM deployment_observations WHERE task_id=?",
                task,
            ),
            "intent": (
                "SELECT final_result,payload,notify_health_result FROM executor_notification_intents WHERE run_id=?",
                run,
            ),
        }
        for label, (sql, param) in queries.items():
            out = dict(await (await db.execute(sql, (param,))).fetchone())
            expected[label] = {
                k: json.loads(v) if k in ("result", "diagnostics", "payload") else v
                for k, v in out.items()
            }
        assert "fixture-secret" not in json.dumps(expected["intent"])
        cases.append(
            dict(
                file=f"final-{i}.db",
                outcome=outcome,
                task=task,
                run=run,
                executor=ex.id,
                finish=finish,
                expected=expected,
            )
        )
    (root / "final.json").write_text(json.dumps(cases))
    print(
        f"{len(cases)} released settlements and sanitized intents, no notifier invoked"
    )


async def compare_recheck(store, db, original):
    from unittest.mock import AsyncMock

    # The preceding released settlement ended in a blocked observation.
    parent = await store.tasks.get(original["task_id"])
    observer = DeploymentReadiness(store, None, None)
    receipt = await observer.enqueue_recheck(parent)
    assert receipt == await observer.enqueue_recheck(parent)
    await db.execute(
        "VACUUM INTO ?", (str(database_path().parent / "before-recheck.db"),)
    )
    claim = await store.tasks.claim("recover")
    assert claim["id"] == receipt["task_id"]
    await store.tasks.start_attempt(claim)
    await observer.begin_recheck(claim)
    child = claim["id"]
    row = dict(
        await (
            await db.execute(
                "SELECT * FROM deployment_observations WHERE task_id=?", (child,)
            )
        ).fetchone()
    )
    assert row["run_id"] == original["run_id"]
    root = database_path().parent
    await db.execute("VACUUM INTO ?", (str(root / "recheck.db"),))
    at = row["started_at"] + 1
    sample = {"outcome": "pending", "message": "Replica not ready", "services": []}
    observer.clock = lambda: at
    observer.probe = AsyncMock(return_value=sample)
    await observer._observe(row)
    p = await store.tasks.get(parent["id"])
    c = await store.tasks.get(child)
    run = await store.get_executor_run(original["run_id"])
    expected = c["result"]["health_check"]
    assert (
        p["result"]["health_recheck"] == run.diagnostics["health_recheck"] == expected
    )
    assert (
        p["result"]["health_check"] == parent["result"]["health_check"]
        and p["state"] == parent["state"]
    )
    (root / "recheck.json").write_text(
        json.dumps(
            {
                "at": at,
                "parent": parent["id"],
                "child": child,
                "run": original["run_id"],
                "sample": sample,
                "expected": expected,
            }
        )
    )


async def compare_recheck_settlements(store):
    from shutil import copyfile
    from releasetracker.config import ExecutorConfig

    root = database_path().parent
    cases = []
    for label, outcome, newer in [
        ("current", "healthy", False),
        ("failed", "unhealthy", False),
        ("obsolete", "healthy", True),
    ]:
        path = root / ("recheck-source-" + label + ".db")
        copyfile(root / "recheck.db", path)
        scratch = SQLiteStorage(str(path), store.system_key_manager)
        try:
            db = await scratch._get_connection()
            row = dict(
                await (
                    await db.execute(
                        "SELECT * FROM deployment_observations ORDER BY task_id DESC LIMIT 1"
                    )
                ).fetchone()
            )
            child, run, executor = (
                row[k] for k in ("task_id", "run_id", "executor_id")
            )
            parent = json.loads(row["finalization"])["recheck_of"]
            finish = int(row["started_at"]) + 10
            sample = {
                "outcome": outcome,
                "message": "Fixture result",
                "services": [],
                "strategy": "runtime_native",
                "performed": True,
            }
            await db.execute(
                "UPDATE deployment_observations SET state='finalizing',outcome=?,result=? WHERE task_id=?",
                (outcome, json.dumps(sample), child),
            )
            if newer:
                await db.execute(
                    "INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at,diagnostics) SELECT id+1,executor_id,'success',started_at,created_at,'{}' FROM executor_run_history WHERE id=?",
                    (run,),
                )
            await db.commit()
            file = f"recheck-settle-{label}.db"
            await db.execute("VACUUM INTO ?", (str(root / file),))
            await DeploymentReadiness(
                scratch, None, None, clock=lambda: finish
            )._finalize(
                row, ExecutorConfig.model_validate_json(row["executor_config"]), sample
            )
            queries = {
                "child": (
                    "SELECT state,result,error_code,message FROM tasks WHERE id=?",
                    child,
                ),
                "parent": (
                    "SELECT state,result,error_code,message FROM tasks WHERE id=?",
                    parent,
                ),
                "attempt": (
                    "SELECT state,result FROM task_attempts WHERE task_id=?",
                    child,
                ),
                "prior_attempt": (
                    "SELECT state,result FROM task_attempts WHERE task_id=?",
                    parent,
                ),
                "run": (
                    "SELECT status,message,diagnostics FROM executor_run_history WHERE id=?",
                    run,
                ),
                "executor": (
                    "SELECT last_result,last_error,last_version FROM executor_status WHERE executor_id=?",
                    executor,
                ),
                "intent": (
                    "SELECT final_result,payload,notify_health_result FROM executor_notification_intents WHERE run_id=? AND final_result LIKE 'readiness_%'",
                    run,
                ),
                "observation": (
                    "SELECT state,outcome FROM deployment_observations WHERE task_id=?",
                    child,
                ),
            }
            if newer:
                queries["newer_run"] = (
                    "SELECT status,message,diagnostics FROM executor_run_history WHERE id=?",
                    run + 1,
                )
            want = {}
            for k, (sql, arg) in queries.items():
                record = await (await db.execute(sql, (arg,))).fetchone()
                want[k] = (
                    None
                    if record is None
                    else {
                        f: json.loads(v)
                        if f in ("result", "diagnostics", "payload")
                        else v
                        for f, v in dict(record).items()
                    }
                )
            assert (want["intent"] is None) == newer
            cases.append(
                dict(
                    label=label,
                    file=file,
                    finish=finish,
                    queries=queries,
                    expected=want,
                )
            )
        finally:
            await scratch.close()
    (root / "recheck-settlements.json").write_text(json.dumps(cases))


async def compare_health_profiles(store):
    from releasetracker.config import ExecutorConfig
    from releasetracker.services.deployment_readiness import snapshot_readiness_profile

    results = []
    for runtime, ref in [
        ("docker", {"mode": "container", "container_name": "fixture"}),
        (
            "kubernetes",
            {"mode": "helm_release", "release_name": "fixture", "namespace": "fixture"},
        ),
    ]:
        for strategy in ["default", "runtime_native", "auto", "http", "tcp"] + (
            ["helm_status"] if runtime == "kubernetes" else []
        ):
            profile = {
                "strategy": strategy,
                "interval_seconds": 2,
                "attempt_timeout_seconds": 2,
                "probe_window_seconds": 5,
                "failure_policy": "mark_degraded",
            }
            if strategy == "default":
                profile = {"use_default_strategy": True}
            if strategy == "http":
                profile["http"] = {"path": "/ready"}
            if strategy == "tcp":
                profile["tcp"] = {"port": 8080}
            executor = ExecutorConfig(
                name="probe-fixture",
                runtime_type=runtime,
                runtime_connection_id=1,
                tracker_name="fixture",
                target_ref=ref,
                health_check=profile,
            )
            frozen = await snapshot_readiness_profile(store, executor)
            results.append(
                dict(
                    mode=ref["mode"],
                    requested=strategy,
                    stored=executor.health_check.model_dump(mode="json"),
                    frozen=frozen,
                )
            )
    (database_path().parent / "health-profiles.json").write_text(json.dumps(results))


asyncio.run(main())
