"""Replay the released queue at fixed timestamps in a newly migrated private instance."""

import asyncio
import json
import sqlite3
import subprocess

from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def run():
    path = database_path()
    assert not path.exists()
    subprocess.run(['/app/backend/scripts/docker-entrypoint.sh', 'migrate'], check=True, capture_output=True)
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    storage = SQLiteStorage(str(path), keys)
    try:
        await storage.initialize()
        q = storage.tasks
        args = dict(kind='fetch', resource_key='test', dedupe_key='fetch:test', target_label='test', trigger_mode='automatic', payload={'z': '镜像', 'a': [1, 1.0, 1e-5]})
        first = await q.enqueue(**args, trigger_key='evt', now=100)
        assert (await q.enqueue(**args, trigger_key='evt', now=101))['id'] == first['id']
        assert (await q.enqueue(**args, now=102))['id'] == first['id']
        worker = await q.claim('fetch', now=110)
        assert worker['id'] == first['id'] and await q.start_attempt(worker, now=111)
        assert not await q.start_attempt(worker, now=112)
        assert await q.heartbeat(worker, lease_seconds=10, now=113)
        assert not await q.finish(worker, 'succeeded', now=123)
        assert await q.recover(now=123) == 1
    finally:
        await storage.close()
    storage = SQLiteStorage(str(path), keys)
    try:
        await storage.initialize()
        q = storage.tasks
        assert (await q.by_trigger('evt'))['id'] == first['id']
        worker = await q.claim('fetch', now=124)
        assert await q.finish(worker, 'queued', due_at=200, code='maintenance_window', now=125)
        assert not await q.claim('fetch', now=199)
        worker = await q.claim('fetch', now=200)
        assert await q.start_attempt(worker, now=201) and await q.finish(worker, 'succeeded', now=202)
    finally:
        await storage.close()
    with sqlite3.connect(path) as db:
        assert not db.execute('PRAGMA foreign_key_check').fetchall()
        queries = {'task': 'SELECT state,payload,attempts,max_retries,due_at,updated_at,owner,lease_until FROM tasks WHERE id=?',
                   'attempts': 'SELECT attempt,started_at,finished_at,state,error_code FROM task_attempts WHERE task_id=? ORDER BY attempt',
                   'triggers': 'SELECT trigger_mode,trigger_key,created_at FROM task_triggers WHERE task_id=? ORDER BY id'}
        print(json.dumps({k: db.execute(sql, (first['id'],)).fetchall() for k, sql in queries.items()}, indent=2, sort_keys=True))


asyncio.run(run())
