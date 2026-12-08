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
# Docker group recovery leaves containers added since capture untouched.
for variant in ('unchanged', 'updated', 'added', 'missing', 'replaced'):
    row = {'container_id': cid, 'container_name': 'api-1', 'runtime_type': 'docker', 'create_config': {'image': 'fixture:old', 'environment': ['A=private']}}
    peer = dict(deepcopy(row), container_id='b' * 64, container_name='worker-1')
    snapshot = {'runtime_type': 'docker', 'mode': 'docker_compose', 'project': 'fixture', 'snapshots': [row, peer]}
    live = deepcopy(snapshot)
    if variant == 'updated':
        live['snapshots'][0]['create_config']['environment'] = ['A=other']
    elif variant == 'added':
        live['snapshots'].append(dict(deepcopy(row), container_id='c' * 64, container_name='api-2'))
    elif variant == 'missing':
        live['snapshots'].pop()
    elif variant == 'replaced':
        live['snapshots'][0]['container_id'] = 'd' * 64
    executor_data = {'id': 7, 'runtime_type': 'docker'}
    conn_data = {'id': 8, 'type': 'docker'}
    executor = SimpleNamespace(target_ref={'mode': 'docker_compose', 'project': 'fixture'}, runtime_connection_id=8, model_dump=Mock(return_value=executor_data))
    adapter = SimpleNamespace(capture_snapshot=AsyncMock(return_value=live))
    connection = SimpleNamespace(model_dump=Mock(return_value=conn_data))
    storage = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'), get_runtime_connection=AsyncMock(return_value=connection))
    review = asyncio.run(build_review(storage, executor, adapter, SimpleNamespace(id=9, snapshot_data=snapshot)))
    cases.append({'snapshot': snapshot, 'live': live, 'executor': executor_data, 'connection': conn_data, 'review': review})
from releasetracker.executors.podman import PodmanRuntimeAdapter
for case in ('podless-added', 'pod-config', 'pod-replaced', 'unchanged'):
    ref = {'mode': 'docker_compose', 'project': 'fixture'}
    row = {'runtime_type': 'podman', 'container_id': cid, 'container_name': 'api-1', 'create_config': {'image': 'fixture:old'}}
    if case != 'podless-added':
        row.update(pod_id='f'*64, pod_relation_payload={'pod_id': 'f'*64, 'pod_name': 'fixture', 'pod_create_infra': True, 'pod_shared_namespaces': ['ipc', 'uts']})
    snapshot = dict(ref, runtime_type='podman', snapshots=[row])
    live = deepcopy(snapshot)
    if case == 'podless-added':
        live['snapshots'].append(dict(row, container_id='b'*64, container_name='peer'))
    elif case == 'pod-config':
        live['snapshots'][0]['create_config']['hostname'] = 'changed'
    elif case == 'pod-replaced':
        live['snapshots'][0].update(pod_id='e'*64, pod_relation_payload=dict(row['pod_relation_payload'], pod_id='e'*64))
    executor_data, conn_data = {'id': 7, 'runtime_type': 'podman'}, {'id': 8, 'type': 'podman'}
    executor = SimpleNamespace(target_ref=ref, runtime_connection_id=8, model_dump=Mock(return_value=executor_data))
    adapter = PodmanRuntimeAdapter(SimpleNamespace(type='podman'), client=object())
    adapter.get_current_image = AsyncMock(return_value='fixture:old')
    adapter.capture_snapshot = AsyncMock(return_value=live)
    connection = SimpleNamespace(model_dump=Mock(return_value=conn_data))
    storage = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'), get_runtime_connection=AsyncMock(return_value=connection))
    review = asyncio.run(build_review(storage, executor, adapter, SimpleNamespace(id=9, snapshot_data=snapshot)))
    cases.append(dict(snapshot=snapshot, live=live, executor=executor_data, connection=conn_data, review=review))
print(json.dumps(cases))
