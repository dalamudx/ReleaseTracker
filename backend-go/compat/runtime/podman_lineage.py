"""Record released Podman rollback lineage checks without a runtime or a worker."""
import asyncio
from copy import deepcopy
import json
import subprocess

from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.deployment_plan import MARKER_KEYS
from releasetracker.services.podman_target_lineage import snapshot_binding, target_fingerprint
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    db_path = database_path()
    assert not db_path.exists()
    subprocess.run(['/app/backend/scripts/docker-entrypoint.sh', 'migrate'], check=True, capture_output=True)
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(db_path), keys)
    try:
        await store.initialize()
        ref = {'mode': 'container', 'container_name': 'fixture'}
        old = {'name': '/fixture', 'container_id': 'a' * 64, 'markers': dict(zip(MARKER_KEYS, ['installation', 'executor:4', '1']))}
        first = await store.podman_lineage.establish(executor_id=4, target_id='executor:4', mode='container', target_fingerprint=target_fingerprint('container', ref), members=[old])
        current = await store.podman_lineage.transition(executor_id=4, expected_generation=1, expected_members=[old], new_members=[dict(old, container_id='b' * 64)], executor_run_id=1)
        historical, latest = snapshot_binding(first), snapshot_binding(current)
        rows = []
        async def check(label, binding, accept=False, executor=4):
            snapshot = {'podman_target_lineage': binding}
            try:
                await store.podman_lineage.validate_snapshot(executor, snapshot)
                reason = ''
            except ValueError as exc:
                reason = str(exc)
            assert (reason == '') == accept, label
            rows.append(dict(label=label, executor=executor, snapshot=snapshot, reason=reason))
        await check('current', latest, True)
        await check('recorded historical', historical, True)
        normalized = deepcopy(historical)
        normalized['members'] = [old]
        await check('normalized historical', normalized, True)
        await check('other executor', latest, executor=5)
        await check('no binding', None)
        await check('other target', dict(latest, target_id='executor:1'))
        await check('other fingerprint', dict(latest, target_fingerprint='changed'))
        await check('future', dict(latest, generation=3))
        await check('boolean generation', dict(latest, generation=True))
        await check('zero generation', dict(latest, generation=0))
        await check('current id on old generation', dict(historical, members=latest['members']))
        await check('old id on current generation', dict(latest, members=historical['members']))
        await check('no members', dict(latest, members=[]))
        await check('missing markers', dict(latest, members=[dict(old, markers={})]))
        await check('invalid marker state', dict(latest, members=[dict(old, marker_state='other')]))
        await check('no stable id', dict(latest, members=[dict(old, container_id='short')]))
        (db_path.parent / 'lineage.json').write_text(json.dumps(rows))
        print(f'{len(rows)} released Podman lineage checks; no container access')
    finally:
        await store.close()


asyncio.run(main())
