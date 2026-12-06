"""Released Helm admission over synthetic declarations; no Helm or Kubernetes writes."""
import asyncio
from copy import deepcopy
from dataclasses import asdict
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_plan import plan_fingerprint
from releasetracker.services.helm_configuration import projection

KEY = "test-only-helm-admission"
A = "sha256:" + "a" * 64
B = "sha256:" + "b" * 64
MANIFEST = """apiVersion: v1
kind: ConfigMap
metadata:
  name: fixture
  namespace: fixture
  uid: dynamic-uid
  resourceVersion: '99'
  labels: {owner: test}
data: {value: synthetic-private-manifest}
status: {ignored: true}
"""

async def main():
    cases, rejected = [], []
    for scenario in ("forward", "same", "republished", "missing_digest", "private_values", "yaml_boolean"):
        ref = dict(mode="helm_release", namespace="fixture", release_name="fixture", chart_name="fixture", workloads=[])
        snapshot = dict(mode="helm_release", runtime_type="kubernetes", namespace="fixture", release_name="fixture", chart_name="fixture", chart_version="1.0", revision=2,
            helm_configuration=dict(schema=1, values={"password": "synthetic-private-value", "list": ["b", "a"], "number": 1.25}, manifest=MANIFEST))
        if scenario == "private_values":
            snapshot["helm_configuration"]["values"] = {"synthetic-private-key": {"名称": [1, None, True]}}
        if scenario == "yaml_boolean":
            snapshot["helm_configuration"]["manifest"] += "extra: {enabled: yes, disabled: off}\n"
        selected = dict(source_id=10, channel="stable", chart_version="1.0" if scenario in ("same", "republished") else "2.0", chart_digest=A if scenario == "same" else B)
        current_digest = None if scenario == "missing_digest" else A
        observed, _ = projection(snapshot, required=True)
        observed["chart_digest"] = current_digest
        markers = [{"releasetracker.io/installation": "fixture"}]
        connection = SimpleNamespace(type="kubernetes", config={"in_cluster": True}, credential_id=None, enabled=True)
        store = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret=KEY), get_runtime_connection=AsyncMock(return_value=connection))
        adapter = SimpleNamespace(validate_target_ref=AsyncMock(), get_managed_markers=AsyncMock(return_value=markers), get_helm_release_version=AsyncMock(return_value="1.0"), get_helm_release_digest=AsyncMock(return_value=current_digest))
        executor = SimpleNamespace(id=1, runtime_connection_id=1, target_ref=ref)
        payload = dict(config_identity="fixture", targets=[selected], policy_bindings=[], selection_revision="r1")
        task = dict(id=4, payload=payload)
        with patch("releasetracker.services.runtime_credentials.materialize_runtime_connection_credentials", AsyncMock(return_value=connection)), \
             patch("releasetracker.services.deployment_diff.capture_current", AsyncMock(return_value=deepcopy(snapshot))), \
             patch("releasetracker.services.deployment_diff.image_targets", AsyncMock(return_value={})), \
             patch("releasetracker.services.deployment_version_evidence.collect_version_evidence", AsyncMock(return_value=[])):
            evidence = await DeployTasks(store, SimpleNamespace(_get_adapter=lambda *args: adapter))._collect_admission_evidence(executor, task, _baseline_proof=False)
        assert "synthetic-private" not in json.dumps(evidence.configuration_diff)
        cases.append(dict(label=scenario, key=KEY, config=connection.config, ref=ref, snapshot=snapshot, observed=observed, selected=selected, current_digest=current_digest, markers=markers, payload=payload,
            evidence=asdict(evidence), identity=evidence.identity_key, evidence_hash=evidence.evidence_hash, fingerprint=plan_fingerprint(task, evidence)))
    for label, manifest in (("duplicate_resource", MANIFEST + "---\n" + MANIFEST), ("timestamp", MANIFEST + "date: 2026-01-01\n"), ("non_string_key", MANIFEST + "extra: {1: value}\n"), ("empty", "")):
        value = deepcopy(snapshot)
        value["helm_configuration"]["manifest"] = manifest
        try:
            projection(value, required=True)
        except ValueError as exc:
            rejected.append(dict(label=label, snapshot=value, error=str(exc)))
        else:
            raise AssertionError(label)
    print(json.dumps(dict(cases=cases, rejected=rejected), ensure_ascii=False, sort_keys=True))

asyncio.run(main())
