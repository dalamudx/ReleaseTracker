"""Replay monitoring episodes in 1.1.19, replacing storage, target checks and I/O only."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

import releasetracker.executors  # noqa: F401 (released application import order)
from releasetracker.services.runtime_health_watch import RuntimeHealthWatch


async def main():
    executor = SimpleNamespace(
        id=7,
        name="fixture",
        health_check=SimpleNamespace(readiness_attempt_timeout_seconds=5),
    )
    store = SimpleNamespace(
        get_executor_config=AsyncMock(return_value=executor), set_setting=AsyncMock()
    )
    observer = SimpleNamespace(
        _supplement=AsyncMock(side_effect=lambda _, __, sample, ___: sample)
    )
    watch = RuntimeHealthWatch(
        store, None, observer, clock=lambda: now, probe=AsyncMock()
    )
    watch.interval = 300
    watch._is_current = AsyncMock(return_value=True)
    prior, cases = {}, []
    with patch(
        "releasetracker.services.runtime_health_watch.enqueue_system_alert",
        new_callable=AsyncMock,
    ) as alert:
        for run, now, outcome, pod in [
            (1, 1000, "healthy", "pod-a"),
            (1, 1299, "pending", None),
            (1, 1300, "healthy", "pod-b"),
            (1, 1600, "unhealthy", None),
            (1, 1900, None, None),
            (1, 2200, "unsupported", None),
            (1, 2500, "healthy", "pod-b"),
            (1, 2800, "superseded", None),
            (1, 3100, "unknown", None),
            (1, 3400, "pending", None),
            (2, 3401, "unhealthy", None),
            (2, 3701, "healthy", None),
        ]:
            now = float(now)
            alert.reset_mock()
            store.set_setting.reset_mock()
            sample = (
                {"outcome": outcome, "message": "fixture-private"} if outcome else None
            )
            if pod:
                sample["pod_stability"] = pod
            watch.probe.side_effect = (
                None if sample else RuntimeError("fixture-private")
            )
            watch.probe.return_value = sample
            checked = await watch.check(
                dict(
                    executor_id=7,
                    run_id=run,
                    watch_state=json.dumps(prior),
                    verification="{}",
                )
            )
            state = prior
            if checked:
                key, raw = store.set_setting.await_args.args
                assert key == "runtime_health.7" and "fixture-private" not in raw
                state = json.loads(raw)
                if alert.await_count:
                    _, dedupe, payload = alert.await_args.args
                    assert (
                        dedupe == f"runtime_health:7:{run}:{state['incident']}"
                        and "fixture-private" not in json.dumps(payload)
                    )
            else:
                store.set_setting.assert_not_awaited()
            cases.append(
                dict(
                    run=run,
                    now=now,
                    prior=prior,
                    sample=sample,
                    checked=checked,
                    want=state,
                    alert=bool(alert.await_count),
                )
            )
            prior = state
    print(json.dumps(cases))


asyncio.run(main())
