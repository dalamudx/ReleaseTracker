"""Freeze the released native Compose deployment configuration hashes (no engine writes)."""
import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

from dataclasses import asdict
from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_plan import plan_fingerprint


async def main():
    cases = []
    for kind in ('docker', 'podman'):
        scenarios = ['one-service', 'both-services', 'alias', 'same', 'private-change', 'masked-name', 'recreated', 'reordered']
        if kind == 'podman':
            scenarios.extend(['pod-infra', 'pod-no-infra', 'pod-default-infra'])
        for case in scenarios:
            members = []
            for i, service in enumerate(('api', 'api', 'worker'), 1):
                members.append(dict(runtime_type=kind, compose_project='demo', compose_service=service,
                                    container_name='client_secret' if case == 'masked-name' and i == 1 else f'demo-{service}-{i}', container_id=str(i) * 64,
                                    create_config={'environment': [f'PRIVATE={case == "private-change"}']},
                                    image='alpine:1', recovery_evidence={'image_id': 'sha256:' + 'a' * 64}))
            targets = {'api': 'alpine:1' if case == 'same' else 'alpine:stable' if case == 'alias' else 'alpine:2'}
            if case == 'both-services':
                targets['worker'] = 'alpine:3'
            ref = {'mode': 'docker_compose', 'project': 'demo'}
            snapshot = {**ref, 'runtime_type': kind, 'snapshots': members}
            if case == 'recreated':
                members[1]['container_id'] = 'f' * 64
            if case == 'reordered':
                members.reverse()
            if case.startswith('pod-'):
                for row in members[:2]:
                    relation = {'pod_id': 'b' * 64, 'pod_name': 'fixture', 'pod_shared_namespaces': []}
                    if case != 'pod-default-infra':
                        relation['pod_create_infra'] = case == 'pod-infra'
                    if case == 'pod-infra':
                        relation['pod_shared_namespaces'] = ['ipc', 'net']
                    row.update(pod_id=relation['pod_id'], pod_name='fixture', pod_relation_payload=relation)
                    row['create_config'].update(hostname=row['container_name'], dns=['192.0.2.1'], dns_search=['fixture.invalid'],
                                                shm_size=4096, extra_hosts={'service': '192.0.2.2'},
                                                ports={'8080/tcp': [['127.0.0.1', 8000], ['', 8001]], '99/udp': ['', 8002]})
                    row['network_config'] = {'endpoints': {'app': {'Aliases': [row['container_id'][:12], 'shared', row['container_name']],
                                                                   'IPAddress': '192.0.2.3', 'IPAMConfig': {'IPv6Address': '2001:db8::1'}}}}
            conn = SimpleNamespace(type=kind, config={'socket': 'unix:///fixture'}, credential_id=None, enabled=True)
            store = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'), get_runtime_connection=AsyncMock(return_value=conn))
            marks = [{'releasetracker.io/managed-by': 'fixture'}]
            adapter = SimpleNamespace(validate_target_ref=AsyncMock(), get_managed_markers=AsyncMock(return_value=marks),
                                      fetch_compose_service_images=AsyncMock(return_value={'api': 'alpine:1', 'worker': 'alpine:1'}))
            if case.startswith('pod-'):
                # Pure projection from the released adapter; it needs no client or socket.
                adapter._pod_create_payload_from_snapshots = object.__new__(PodmanRuntimeAdapter)._pod_create_payload_from_snapshots
            executor = SimpleNamespace(id=1, runtime_connection_id=1, target_ref=ref)
            proofs = [dict(service=s, source_id=i, channel_name='stable', target=[image.split(':')[-1], None],
                           same_artifact=case == 'same', aliases=['stable'] if case == 'alias' else []) for i, (s, image) in enumerate(targets.items(), 1)]
            task = {'id': 4, 'payload': {'config_identity': 'fixture', 'targets': [dict(service=p['service'], source_id=p['source_id'], channel='stable', target=p['target']) for p in proofs]}}
            with (patch('releasetracker.services.runtime_credentials.materialize_runtime_connection_credentials', AsyncMock(return_value=conn)),
                  patch('releasetracker.services.deployment_diff.capture_current', AsyncMock(return_value=snapshot)),
                  patch('releasetracker.services.deployment_diff.image_targets', AsyncMock(return_value=targets)),
                  patch('releasetracker.services.deployment_version_evidence.collect_version_evidence', AsyncMock(return_value=proofs))):
                ev = await DeployTasks(store, SimpleNamespace(_get_adapter=lambda *_: adapter))._collect_admission_evidence(executor, task, _baseline_proof=False)
            cases.append(dict(name=kind+'/'+case, kind=kind, config=conn.config, ref=ref, snapshot=snapshot, targets=targets, proofs=proofs,
                              markers=marks, payload=task['payload'], evidence=asdict(ev), fingerprint=plan_fingerprint(task, ev)))
    print(json.dumps(cases))


asyncio.run(main())
