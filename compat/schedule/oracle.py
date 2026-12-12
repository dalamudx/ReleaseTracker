"""Exercise released scheduling and pre-write authorization; no runtime operation or sockets."""

import asyncio
import json
from datetime import datetime
from types import SimpleNamespace
from unittest.mock import AsyncMock
from zoneinfo import ZoneInfo

from releasetracker.config import MaintenanceWindowConfig
from releasetracker.executor_scheduler import ExecutorScheduler
from releasetracker.services.deploy_tasks import DeployTasks


async def run():
    tz = ZoneInfo('America/New_York')
    scheduler = object.__new__(ExecutorScheduler)
    scheduler._system_timezone = tz.key
    scheduler._refresh_system_timezone = AsyncMock()
    deploy = object.__new__(DeployTasks)
    deploy.scheduler = scheduler
    deploy.storage = SimpleNamespace(tasks=SimpleNamespace(get=AsyncMock(return_value={'result': {}})))
    rows = []
    for case, stamp, start, end, days in [
        ('before_midnight_window', '2025-01-06T06:00:00+00:00', '23:00', '02:00', [0]),
        ('after_midnight_window', '2025-01-07T06:00:00+00:00', '23:00', '02:00', [0]),
        ('spring_gap', '2025-03-09T06:00:00+00:00', '02:30', '02:31', []),
        ('fall_first_hour', '2025-11-02T05:10:00+00:00', '01:30', '01:31', []),
        ('fall_second_hour', '2025-11-02T06:10:00+00:00', '01:30', '01:31', []),
    ]:
        now = datetime.fromisoformat(stamp)
        scheduler._now_provider = lambda: now
        w = MaintenanceWindowConfig(start_time=start, end_time=end, days_of_week=days)
        executor = SimpleNamespace(id=1, enabled=True, update_mode='maintenance_window', maintenance_window=w)
        wait = scheduler._seconds_until_next_maintenance_window(w)
        allowed = scheduler._within_maintenance_window(w)
        try:
            await deploy._verify_mutation_window({'id': 1, 'payload': {'manual': False}}, executor)
            write_gate = True
        except ValueError as exc:
            assert str(exc) == 'maintenance window closed before mutation'
            write_gate = False
        assert allowed == write_gate
        scheduler._now_provider = lambda: datetime(2025, 1, 5, tzinfo=tz) if days else now
        segments = scheduler._collect_maintenance_cleanup_segments([executor])
        cleanup = any(i.start_at <= now.astimezone(tz) < i.end_at for i in segments)
        rows.append(dict(case=case, now=stamp, start=start, end=end, days=days, seconds=wait, write_gate=write_gate, cleanup=cleanup))
    print(json.dumps(rows, sort_keys=True, indent=2))


asyncio.run(run())
