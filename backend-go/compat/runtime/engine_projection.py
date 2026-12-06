"""Capture private comparison inputs from 1.1.19; no daemon or deployment."""
import json
import asyncio
from copy import deepcopy
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock
from releasetracker.services.recovery_diff import build_review, project

cid = 'a' * 64
cases = []
for runtime in ('docker', 'podman'):
    for extra in [
        {},
        {'create_config': {'image': 'nginx:old', 'environment': ['A=one', 'B=two']}},
        {'create_config': {'image': 'nginx:old', 'env': ['A=one', 'A=two']}, 'recovery_evidence': {'image_id': 'sha256:' + 'b' * 64}},
        {'create_config': {}, 'network_config': {'network_mode': 'bridge', 'endpoints': {'net': {'Aliases': [cid, 'z', cid[:12], 'a'], 'Links': ['b', 'a'], 'IPAddress': 'ignored', 'IPAMConfig': {'IPv4Address': '192.0.2.2', 'IPv6Address': '2001:db8::2'}}, 'empty': {}}}},
    ]:
        snapshot = {'container_id': cid, 'runtime_type': runtime, 'image': 'nginx:old', **extra}
        projection, scope = project(snapshot, desired=True)
        assert scope == 'container_configuration'
        live = deepcopy(snapshot)
        live.update(container_id='c' * 64, container_name='fixture')
        live.setdefault('create_config', {})['image'] = 'nginx:live'
        if 'environment' in live['create_config']:
            live['create_config']['environment'][0] = 'A=changed'
        if 'recovery_evidence' in live:
            live['recovery_evidence']['image_id'] = 'sha256:' + 'c' * 64
        executor_data = {'id': 7, 'runtime_type': runtime}
        conn_data = {'id': 8, 'type': runtime}
        executor = SimpleNamespace(target_ref={'mode': 'container'}, runtime_connection_id=8, model_dump=Mock(return_value=executor_data))
        storage = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'), get_runtime_connection=AsyncMock(return_value=SimpleNamespace(model_dump=Mock(return_value=conn_data))))
        adapter = SimpleNamespace(capture_snapshot=AsyncMock(return_value=live))
        review = asyncio.run(build_review(storage, executor, adapter, SimpleNamespace(id=9, snapshot_data=snapshot)))
        cases.append({'snapshot': snapshot, 'expected': projection, 'live': live, 'executor': executor_data, 'connection': conn_data, 'review': review})
print(json.dumps(cases))
