"""Validate the persisted Go fixture with the released Compose recovery reader (no runtime writes)."""
import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

from releasetracker.executors import docker_identity
from releasetracker.executors.docker import DockerRuntimeAdapter

root = Path('/replay')
snapshot = json.loads((root / 'group-snapshot.json').read_text())
daemon = (root / 'daemon').read_text().strip()
adapter = DockerRuntimeAdapter(SimpleNamespace(type='docker'), client=SimpleNamespace(info=lambda: {'ID': daemon}))
ref = {'mode': 'docker_compose', 'project': 'review-group'}
asyncio.run(adapter.validate_snapshot(ref, snapshot))
docker_identity.verify_group(adapter, snapshot)
assert snapshot['image'] == 'api=fixture:old' and snapshot['services'] == []
assert [row['container_name'] for row in snapshot['snapshots']] == ['review-api-1', 'review-api-2', 'review-worker-1']
print('Released adapter accepted all three persisted Compose members and their engine identity.')
