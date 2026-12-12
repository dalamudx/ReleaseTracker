"""Compare single-container admission with the released collector, without a runtime write."""
import asyncio
from dataclasses import asdict
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_plan import plan_fingerprint


async def main():
    rows = []
    for kind in ("docker", "podman"):
        for case in ("forward", "same", "recreated", "private-change", "id-only"):
            cid = ("b" if case == "recreated" else "a") * 64
            ref = {"mode": "container", "container_id": cid}
            if case != "id-only":
                ref["container_name"] = "fixture"
            image = "nginx:1"
            target = image if case == "same" else "nginx:2"
            digest = "sha256:" + "d" * 64 if case != "id-only" else None
            snapshot = dict(runtime_type=kind, container_name="fixture", container_id=cid, image=image,
                            create_config={"image": image, "environment": ["PRIVATE=" + ("changed" if case == "private-change" else "synthetic")]},
                            recovery_evidence={"image_id": "sha256:" + "f" * 64}, host_config={"ReadonlyRootfs": True})
            markers = [{"releasetracker.io/managed-by": "fixture"}]
            proofs = [{"service": None, "source_id": 1, "channel_name": "stable", "target": ["2", digest], "same_artifact": case == "same", "image_ids": [snapshot["recovery_evidence"]["image_id"]], "aliases": ["1"]}]
            connection = SimpleNamespace(type=kind, config={"socket": "unix:///fixture"}, credential_id=None, enabled=True)
            store = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret="fixture"), get_runtime_connection=AsyncMock(return_value=connection))
            adapter = SimpleNamespace(validate_target_ref=AsyncMock(), get_managed_markers=AsyncMock(return_value=markers), get_current_image=AsyncMock(return_value=image), get_current_image_digest=AsyncMock(return_value=digest))
            executor = SimpleNamespace(id=1, runtime_connection_id=1, target_ref=ref)
            task = {"id": 4, "payload": {"config_identity": "fixture", "targets": [{"source_id": 1, "channel": "stable", "target": proofs[0]["target"]}]}}
            with (patch("releasetracker.services.runtime_credentials.materialize_runtime_connection_credentials", AsyncMock(return_value=connection)),
                  patch("releasetracker.services.deployment_diff.capture_current", AsyncMock(return_value=snapshot)),
                  patch("releasetracker.services.deployment_diff.image_targets", AsyncMock(return_value={None: target})),
                  patch("releasetracker.services.deployment_version_evidence.collect_version_evidence", AsyncMock(return_value=proofs))):
                ev = await DeployTasks(store, SimpleNamespace(_get_adapter=lambda *_: adapter))._collect_admission_evidence(executor, task, _baseline_proof=False)
            rows.append(dict(name=kind+"/"+case, kind=kind, config=connection.config, ref=ref, snapshot=snapshot, target=target, digest=digest, markers=markers, proofs=proofs, payload=task["payload"], evidence=asdict(ev), fingerprint=plan_fingerprint(task, ev)))
    print(json.dumps(rows))


asyncio.run(main())
