"""Replay bounded Go snapshot reads through the released SDK and artifact collector."""
import json
from types import SimpleNamespace
from kubernetes import client
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.executors.kubernetes_artifact_evidence import collect

with open('/fixtures.json') as f:
    cases = json.load(f)
assert len(cases) == 31
with client.ApiClient() as api:
    for case in cases:
        replies = iter(case['responses'])
        kind = case['kind']
        adapter = KubernetesRuntimeAdapter.__new__(KubernetesRuntimeAdapter)
        adapter._api_client = api
        def decode(model):
            return api._ApiClient__deserialize(next(replies), model)
        def workload(*args, **kwargs):
            return adapter._workload_from_obj(kind, decode('V1'+kind))
        first = workload()
        adapter._get_workload = workload
        adapter._get_apps_api = lambda: SimpleNamespace(
            list_namespaced_replica_set=lambda *a, **k: decode('V1ReplicaSetList'),
            read_namespaced_controller_revision=lambda *a, **k: decode('V1ControllerRevision'),
            list_namespaced_controller_revision=lambda *a, **k: decode('V1ControllerRevisionList'))
        adapter._get_core_api = lambda: SimpleNamespace(list_namespaced_pod=lambda *a, **k: decode('V1PodList'))
        images = {c['name']: c['image'] for c in first['api_spec']['template']['spec']['containers']}
        snapshot = dict(mode='kubernetes_workload', runtime_type='kubernetes', kind=kind, namespace='test', name='fixture', recovery_scope='workload_spec', containers=images, workload=first)
        proof = collect(adapter, snapshot)
        go = case['snapshot']
        if go is None:
            assert proof['status'] == 'unavailable', (case['label'], proof)
            assert proof['reason'] != 'evidence_read_failed', (case['label'], proof)
        else:
            assert go['artifact_evidence'] == proof, (case['label'], go['artifact_evidence'], proof)
        assert next(replies, None) is None, case['label']
        print(case['label']+': '+proof['status'])
print('31 released snapshot captures match; no network or writes')
