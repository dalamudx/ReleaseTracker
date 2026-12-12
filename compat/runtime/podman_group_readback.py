"""Check Go's decrypted group snapshot with the released native reader, without a socket."""
import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch
from urllib.parse import urlsplit

import podman
import requests
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.services.recovery_diff import build_review

from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.services.podman_target_lineage import normalize_members, target_fingerprint

snapshot = json.loads(Path('/snapshot.json').read_text())
ref = {'mode': 'docker_compose', 'project': 'review'}
adapter = PodmanRuntimeAdapter(SimpleNamespace(type='podman'), client=SimpleNamespace())
asyncio.run(adapter.validate_snapshot(ref, snapshot))
lineage = snapshot['podman_target_lineage']
assert lineage['target_fingerprint'] == target_fingerprint('docker_compose', ref)
assert lineage['generation'] == 1 and normalize_members(lineage['members']) == lineage['members']
rows = {r['container_name']: r for r in snapshot['snapshots']}
assert set(rows) == {'api-1', 'api-2', 'worker'}
assert rows['api-1']['pod_id'] and rows['api-1']['pod_id'] == rows['api-2']['pod_id']
assert not rows['worker'].get('pod_id')
assert {m['name']: m['container_id'] for m in lineage['members']} == {k: r['container_id'] for k, r in rows.items()}
print('Released Podman reader accepted both replicas, their parent Pod and the unbound member.')

# Replay read-only wire evidence, not a projection produced by Go.
base = Path('/replay')
listed = json.loads((base / 'list.json').read_text())
pod = json.loads((base / 'pod.json').read_text())
routes = {'containers/json': listed, 'info': json.loads((base / 'info.json').read_text()), f"pods/{pod['Id']}/json": pod}
for item in listed:
    c = json.loads((base / (item['Id'] + '.json')).read_text())
    for name in (c['Id'], c['Name']):
        routes[f'containers/{name}/json'] = c


def send(session, req, **kwargs):
    path = urlsplit(req.url).path.split('/libpod/')[-1]
    assert req.method == 'GET' and path in routes, path
    response = requests.Response()
    response.request, response.url, response.status_code = req, req.url, 200
    response.headers['Content-Type'] = 'application/json'
    response._content = json.dumps(routes[path]).encode()
    return response


async def compare():
    data = json.loads(Path('/review.json').read_text())
    ex, conn = data['executor'], data['connection']
    storage = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret=data['key']), get_runtime_connection=AsyncMock(return_value=SimpleNamespace(model_dump=Mock(return_value=conn))))
    executor = SimpleNamespace(runtime_connection_id=conn['id'], target_ref=ex['target_ref'], model_dump=Mock(return_value=ex))
    with patch.object(requests.Session, 'send', send):
        client = podman.PodmanClient(base_url='http://fixture.invalid:2375', version='4.0.0')
        native = PodmanRuntimeAdapter(RuntimeConnectionConfig(name='fixture', type='podman', config={'socket': 'tcp://fixture.invalid:2375'}), client=client)
        try:
            review = await build_review(storage, executor, native, SimpleNamespace(id=data['id'], snapshot_data=snapshot))
            assert review['review_fingerprint'] == data['fingerprint'], 'released live review fingerprint differs'
        finally:
            await native.close()
            client.close()


asyncio.run(compare())
print('Released live recovery fingerprint matches both running replicas and the unbound member.')
