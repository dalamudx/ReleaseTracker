"""Independent runtime checks for a two-replica service on the owned CE endpoint."""

import asyncio
import json
import sqlite3
import os
from pathlib import Path

import real_portainer_fixture as fixture
from releasetracker.executors import portainer_recovery


async def verify_replacements(work, owned, api, adapter, ref, key, compose, pinned):
    async def inspect(name):
        result = await fixture.podman('exec', owned.engine_name, 'docker', 'container', 'inspect', name)
        return json.loads(result.stdout)[0]

    async with asyncio.timeout(60):
        while True:
            groups = await portainer_recovery.containers(adapter, ref)
            if len(groups.get('worker', [])) == 1 and len(groups.get('api', [])) == 2 and all(
                r['state']['Running'] for rows in groups.values() for r in rows
            ):
                break
            await asyncio.sleep(0.2)
    old = {}
    for row in groups['api']:
        member = await inspect(row['id'])
        old[member['Config']['Labels']['com.docker.compose.container-number']] = member
    assert set(old) == {'1', '2'}
    peer = await inspect(groups['worker'][0]['id'])
    endpoint = ref['endpoint_id']
    response = await api.get(f'/api/endpoints/{endpoint}/docker/images/{pinned}/json')
    response.raise_for_status()
    approved = response.json()['Id']
    assert all(member['Image'] == peer['Image'] != approved for member in old.values())
    (work / 'fixture.json').write_text(json.dumps(dict(Base=owned.base_url, Key=key, Pin=pinned, Digest=pinned.split('@')[1],
        ReplicaTag=fixture.OLD_IMAGE.rsplit(':', 1)[1], Endpoint=endpoint, Stack=ref['stack_id'])))
    proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
        '-run', '^TestOwnedPortainerQueueApproval$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
        env={**os.environ, 'RT_PORTAINER_DIR': str(work)})
    assert await proc.wait() == 0
    intent = json.loads((work / 'intent.json').read_text())
    assert intent['service'] == 'api' and intent['approved_image'] == pinned
    assert intent['members'] == [dict(replica=slot, previous_container_id=old[slot]['Id'],
                                      previous_image_id=old[slot]['Image']) for slot in ('1', '2')]
    proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
        '-run', '^TestOwnedReadScopedReplica$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
        env={**os.environ, 'RT_PORTAINER_DIR': str(work)})
    assert await proc.wait() == 0
    failure = os.getenv('RT_STACK_MULTI_RECEIPT_FAIL') == '1'
    with sqlite3.connect(f'file:{work}/releases.db?mode=ro', uri=True) as db:
        [(saved,)] = db.execute("SELECT json_extract(payload,'$.stack_submission.candidate_ids') FROM tasks WHERE kind='deploy'")
    receipts = json.loads(saved)
    assert len(receipts) == (1 if failure else 2)
    for slot, previous in old.items():
        if failure and slot == '2':
            assert await inspect(previous['Id']) == previous
            pending = await inspect('rt-candidate-' + previous['Id'])
            assert pending['Image'] == approved and pending['State']['Status'] == 'created'
            continue
        actual = await inspect(receipts[int(slot) - 1])
        assert actual['Id'] != previous['Id'] and actual['Name'] == previous['Name']
        assert actual['Image'] == approved and actual['Config']['Image'] == pinned and actual['State']['Running']
        labels = actual['Config']['Labels']
        assert labels['com.docker.compose.container-number'] == slot and labels['com.docker.compose.service'] == 'api'
        assert labels['com.docker.compose.project'] == ref['stack_name']
    assert await inspect(peer['Id']) == peer
    assert await adapter.fetch_stack_file(endpoint_id=endpoint, stack_id=ref['stack_id']) == compose
    print(f'CE two replicas: slot 1 updated; slot 2 {"receipt rejected before stop" if failure else "updated"}; peer unchanged', flush=True)
    if failure:
        return
    before_restore = [await inspect(cid) for cid in receipts]
    async def restore(**flags):
        proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
            '-run', '^TestOwnedPortainerQueueRestore$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
            env={**os.environ, 'RT_PORTAINER_DIR': str(work), **flags})
        assert await proc.wait() == 0

    path = f'/api/endpoints/{endpoint}/docker/containers/{receipts[1]}/update'
    original_policy = before_restore[1]['HostConfig']['RestartPolicy']
    (await api.post(path, json={'RestartPolicy': {'Name': 'on-failure', 'MaximumRetryCount': 2}})).raise_for_status()
    await restore(RT_STACK_REPLICA_DRIFT_CHECK='1')
    (await api.post(path, json={'RestartPolicy': original_policy})).raise_for_status()
    before_restore[1] = await inspect(receipts[1])
    await restore()
    denied = os.getenv('RT_STACK_REPLICA_RESTORE_RECEIPT_FAIL') == '1'
    with sqlite3.connect(f'file:{work}/releases.db?mode=ro', uri=True) as db:
        [(saved, state, attempts)] = db.execute("SELECT json_extract(result,'$.replica_candidate_ids'), state, attempts FROM tasks WHERE kind='recover'")
    restored = json.loads(saved)
    assert attempts == 1 and state == ('needs_attention' if denied else 'succeeded') and len(restored) == (1 if denied else 2)
    for n, cid in enumerate(restored):
        v = await inspect(cid)
        original = old[str(n + 1)]
        assert v['Id'] not in receipts and v['State']['Running'] and v['Image'] == original['Image'] != approved
        assert v['Name'] == original['Name'] and v['Config']['Labels'] == original['Config']['Labels']
        assert v['Mounts'] == original['Mounts'] and v['Config']['Env'] == original['Config']['Env']
    if denied:
        await restore(RT_STACK_REPLICA_REOPEN='1')
        assert await inspect(receipts[1]) == before_restore[1]
        pending = await inspect('rt-candidate-' + receipts[1])
        assert pending['State']['Status'] == 'created' and pending['Image'] == old['2']['Image']
    assert await inspect(peer['Id']) == peer
    assert await adapter.fetch_stack_file(endpoint_id=endpoint, stack_id=ref['stack_id']) == compose
    print(f'CE two-replica snapshot restore: {state}, {len(restored)} recorded; peer unchanged', flush=True)
