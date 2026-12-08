"""Check Go's decrypted group snapshot with the released native reader, without a socket."""
import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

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
