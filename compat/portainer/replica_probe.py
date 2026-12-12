"""Verify queued single-replica writes independently through native inspect and DNS."""

import json
import asyncio
import os
from pathlib import Path

import real_portainer_fixture as fixture
from releasetracker.executors import portainer_recovery


def fixture_compose(image):
    return f'''services:
  api:
    image: {image}
    environment:
      RT_PROBE: scoped
    command: ["sh", "-c", "echo boot >> /state/boots; exec sleep infinity"]
    volumes:
      - state:/state
    networks:
      default:
        aliases: [probe-api]
    stop_grace_period: 1s
  worker:
    image: {image}
    command: ["sleep", "infinity"]
volumes:
  state:
'''


async def replace_and_restore(work, owned, api, adapter, ref, compose, pinned):
    async def docker(*args):
        return (await fixture.podman("exec", owned.engine_name, "docker", *args)).stdout.strip()

    async def inspect(cid):
        return json.loads(await docker("container", "inspect", cid))[0]

    root = f"/api/endpoints/{ref['endpoint_id']}/docker"

    groups = await portainer_recovery.containers(adapter, ref)
    (bound,), (peer,) = groups['api'], groups['worker']
    async def get(path):
        response = await api.get(root + path)
        response.raise_for_status()
        return response.json()

    original = await get(f"/containers/{bound['id']}/json")
    held = await inspect(peer['id'])
    assert original['Id'] == bound['id'] and original['State']['Running']
    name = original['Name'].lstrip('/')
    cfg, host = original['Config'], original['HostConfig']
    (net,) = original['NetworkSettings']['Networks']
    network = original['NetworkSettings']['Networks'][net]
    (mount,) = original['Mounts']
    assert mount['Type'] == 'volume' and mount['RW'] and mount['Destination'] == '/state'
    assert name in network['Aliases'] and 'probe-api' in network['Aliases']
    labels = cfg['Labels']
    assert labels['com.docker.compose.project'] == ref['stack_name']
    assert labels['com.docker.compose.service'] == 'api' and labels['com.docker.compose.container-number'] == '1'
    assert 'RT_PROBE=scoped' in cfg['Env'] and host['NetworkMode'] == net
    assert labels['com.docker.compose.image'] == original['Image']
    old_image = await get(f"/images/{original['Image']}/json")
    assert old_image['Id'] == original['Image']
    repo = fixture.OLD_IMAGE.rsplit(':', 1)[0]
    (old_pin,) = [digest for digest in old_image['RepoDigests'] if digest.startswith(repo + '@sha256:')]
    assert old_pin != pinned and '@sha256:' in old_pin
    cid = bound['id']
    for boots, target in enumerate((pinned, old_pin), start=2):
        image = await get(f'/images/{target}/json')
        assert target in image['RepoDigests']
        image_id = image['Id']
        assert image_id == await docker('image', 'inspect', '--format', '{{.Id}}', target)
        assert (image_id == original['Image']) == (target == old_pin)
        expected_labels = {**labels, 'com.docker.compose.image': image_id}
        if boots == 2:
            proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
                '-run', '^TestOwnedPortainerQueueApproval$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
                env={**os.environ, 'RT_PORTAINER_DIR': str(work)})
            assert await proc.wait() == 0
            if os.getenv('RT_STACK_REPLICA_LOST_ACK') == '1':
                assert (await inspect(cid))['State'] == original['State']
                assert (await inspect(peer['id'])) == held
                candidate = await inspect('rt-candidate-' + cid)
                assert candidate['State']['Status'] == 'created' and candidate['Image'] == image_id
                assert await adapter.fetch_stack_file(endpoint_id=ref['endpoint_id'], stack_id=ref['stack_id']) == compose
                print('Lost create reply: exactly one stopped candidate, both original services unchanged; task needs attention', flush=True)
                return
            intent = json.loads((work / 'intent.json').read_text())
            assert intent['service'] == 'api' and intent['previous_container_id'] == cid
            assert intent['declared_image'] == fixture.OLD_IMAGE and intent['approved_image'] == target
            expected_labels.update(json.loads((work / 'owner.json').read_text()))
            candidate = (work / 'candidate-id').read_text()
        else:
            async def restart_policy(policy):
                response = await api.post(f'{root}/containers/{cid}/update', json={'RestartPolicy': policy})
                response.raise_for_status()

            prev_policy = (await inspect(cid))['HostConfig']['RestartPolicy']
            await restart_policy({'Name': 'on-failure', 'MaximumRetryCount': 2})
            proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
                '-run', '^TestOwnedPortainerQueueRestore$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
                env={**os.environ, 'RT_PORTAINER_DIR': str(work), 'RT_STACK_REPLICA_DRIFT_CHECK': '1'})
            assert await proc.wait() == 0
            await restart_policy(prev_policy)
            deployed_state = (await inspect(cid))['State']
            proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
                '-run', '^TestOwnedPortainerQueueRestore$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
                env={**os.environ, 'RT_PORTAINER_DIR': str(work)})
            assert await proc.wait() == 0
            if os.getenv('RT_STACK_REPLICA_RESTORE_RECEIPT_FAIL') == '1':
                assert (await inspect(cid))['State'] == deployed_state
                assert (await inspect('rt-candidate-' + cid))['State']['Status'] == 'created'
                assert (await inspect(peer['id'])) == held
                assert (await docker('exec', cid, 'cat', '/state/boots')).splitlines() == ['boot'] * 2
                assert await adapter.fetch_stack_file(endpoint_id=ref['endpoint_id'], stack_id=ref['stack_id']) == compose
                print('Recovery receipt rejected: B still running, A unchanged, no retry', flush=True)
                return
            candidate = (work / 'restored-candidate-id').read_text()
            assert candidate not in (original['Id'], cid)
        actual = await inspect(candidate)
        assert actual['Name'] == original['Name'] and actual['State']['Running'] and actual['Image'] == image_id
        assert actual['Config']['Image'] == target and actual['Config']['Labels'] == expected_labels
        assert actual['Config']['Cmd'] == cfg['Cmd'] and actual['Config']['Env'] == cfg['Env']
        assert actual['Mounts'] == original['Mounts']
        endpoint = actual['NetworkSettings']['Networks'][net]
        assert endpoint['NetworkID'] == network['NetworkID'] and set(endpoint['Aliases']) == set(network['Aliases'])
        assert endpoint['IPAddress'] in (await docker('exec', peer['id'], 'getent', 'hosts', 'probe-api')).split()
        assert (await docker('exec', candidate, 'cat', '/state/boots')).splitlines() == ['boot'] * boots
        cid = candidate
        if boots == 2:
            proc = await asyncio.create_subprocess_exec('go', 'test', '-mod=readonly', './repository/sqlite',
                '-run', '^TestOwnedReadScopedReplica$', '-count=1', '-v', cwd=Path(__file__).resolve().parents[2] / 'backend',
                env={**os.environ, 'RT_PORTAINER_DIR': str(work)})
            assert await proc.wait() == 0
        await fixture.wait_native_stack(adapter, ref, {'api': target, 'worker': fixture.OLD_IMAGE},
                                        {'api': image_id, 'worker': held['Image']})
        peer_now = await inspect(peer['id'])
        for key in ('Id', 'Image', 'Config', 'Mounts', 'HostConfig', 'NetworkSettings'):
            assert peer_now[key] == held[key], key
        assert peer_now['State']['StartedAt'] == held['State']['StartedAt'] and peer_now['State']['Running']
        assert await adapter.fetch_stack_file(endpoint_id=ref['endpoint_id'], stack_id=ref['stack_id']) == compose
        print(f'Portainer scoped replica: boot {boots}, pinned image verified; named volume, DNS, owner and peer verified', flush=True)
