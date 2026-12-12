"""Released read-only admission projection over synthetic adapter responses; no runtime writes."""
import asyncio
from copy import deepcopy
from dataclasses import asdict
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_plan import plan_fingerprint

KEY = "test-only-kube-admission"
A = "sha256:" + "a" * 64
B = "sha256:" + "b" * 64

async def main():
    rows = []
    for kind in ("Deployment", "StatefulSet", "DaemonSet"):
        for scenario in ("forward", "same", "refresh", "legacy"):
            ref = dict(mode="kubernetes_workload", namespace="fixture", kind=kind, name="fixture")
            image = "nginx:1.27"
            target = image if scenario in ("same", "refresh") else "nginx:1.28"
            containers = {"a": image, "b": image}
            spec = dict(replicas=1, template=dict(metadata=dict(labels={"app": "fixture"}), spec=dict(containers=[
                dict(name=name, image=image, imagePullPolicy="Never" if scenario == "refresh" else "IfNotPresent", env=[dict(name="PRIVATE", value="synthetic-secret")])
                for name in containers
            ])))
            snapshot = dict(mode="kubernetes_workload", runtime_type="kubernetes", namespace="fixture", kind=kind, name="fixture", containers=containers,
                recovery_scope="container_images" if scenario == "legacy" else "workload_spec",
                workload=dict(metadata=dict(uid="fixture-uid"), api_spec=spec),
                artifact_evidence=dict(status="unavailable", reason="legacy_scope") if scenario == "legacy" else dict(status="verified", images={"containers": {name: "docker.io/library/nginx@" + A for name in containers}}))
            proofs = [dict(service="b", source_id=10, channel_name="stable", target=[target.split(":")[-1], A if scenario == "same" else B], aliases=[], image_ids=["docker.io/library/nginx@" + A], same_artifact=scenario == "same")]
            markers = [{"releasetracker.io/installation": "fixture"}]
            connection = SimpleNamespace(type="kubernetes", config={"in_cluster": True}, credential_id=None, enabled=True)
            store = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret=KEY), get_runtime_connection=AsyncMock(return_value=connection))
            adapter = SimpleNamespace(validate_target_ref=AsyncMock(), get_managed_markers=AsyncMock(return_value=markers), fetch_workload_service_images=AsyncMock(return_value=containers))
            scheduler = SimpleNamespace(_get_adapter=lambda *args: adapter)
            executor = SimpleNamespace(id=1, runtime_connection_id=1, target_ref=ref)
            payload = dict(config_identity="fixture", targets=[dict(source_id=10, channel="stable", target=proofs[0]["target"])], policy_bindings=[dict(service="b", tracker_source_id=10, channel_name="stable")], selection_revision="r1")
            task = dict(id=4, payload=payload)
            with patch("releasetracker.services.runtime_credentials.materialize_runtime_connection_credentials", AsyncMock(return_value=connection)), \
                 patch("releasetracker.services.deployment_diff.capture_current", AsyncMock(return_value=deepcopy(snapshot))), \
                 patch("releasetracker.services.deployment_diff.image_targets", AsyncMock(return_value={"b": target})), \
                 patch("releasetracker.services.deployment_version_evidence.collect_version_evidence", AsyncMock(return_value=proofs)):
                evidence = await DeployTasks(store, scheduler)._collect_admission_evidence(executor, task, _baseline_proof=False)
            assert "synthetic-secret" not in json.dumps(evidence.configuration_diff)
            rows.append(dict(label=kind+"/"+scenario, key=KEY, config=connection.config, ref=ref, snapshot=snapshot, targets={"b": target}, markers=markers, proofs=proofs, payload=payload,
                evidence=asdict(evidence), identity=evidence.identity_key, evidence_hash=evidence.evidence_hash, fingerprint=plan_fingerprint(task, evidence)))
    print(json.dumps(rows, ensure_ascii=False, sort_keys=True))

asyncio.run(main())
