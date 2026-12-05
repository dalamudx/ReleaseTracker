"""Exercise the released one-shot probe with an owned, Ready Pod and an inconclusive registry lookup. No cluster or credentials."""

import asyncio
from types import SimpleNamespace as NS
from unittest.mock import AsyncMock, patch

import releasetracker.executors  # Match the released application import order.
from releasetracker.services import deployment_readiness_probes as probe
from releasetracker.services import kubernetes_pod_diagnostics as pods
from releasetracker.services import manifest_verification as manifests


async def main():
    name = "Deployment/fixture"
    digest = "sha256:" + "1" * 64
    platform = "sha256:" + "2" * 64
    ref = {
        "mode": "kubernetes_workload",
        "kind": "Deployment",
        "name": "fixture",
        "namespace": "fixture",
    }
    ex = NS(target_ref=ref)
    for pinned in (False, True):
        image = "nginx@" + digest if pinned else "nginx:stable"
        images = {"web": image}
        workload = {
            "kind": "Deployment",
            "metadata": {"uid": "target", "generation": 2},
            "spec": {"replicas": 1},
            "containers": [{"name": "web", "image": image}],
            "status": {
                "observedGeneration": 2,
                "updatedReplicas": 1,
                "readyReplicas": 1,
                "replicas": 1,
                "availableReplicas": 1,
                "conditions": [
                    {
                        "type": "Progressing",
                        "status": "True",
                        "reason": "NewReplicaSetAvailable",
                    }
                ],
            },
        }
        verification = {
            "services": [{"service": "web", "to_version": image}],
            "submitted_at": 3,
            "observe_pod_stability": True,
            "target_digests": {"web": digest},
            "target": {
                "kind": "kubernetes_workload",
                "submitted_images": images,
                "workloads": {name: {"metadata": workload["metadata"]}},
            },
            "baseline": {
                "workloads": {name: {"metadata": {"uid": "target", "generation": 1}}}
            },
        }
        current = {"kind": "kubernetes_workload", "workloads": {name: workload}}
        pod = NS(
            metadata=NS(uid="pod-1"),
            status=NS(
                container_statuses=[
                    NS(
                        name="web",
                        ready=True,
                        restart_count=0,
                        image_id="nginx@" + platform,
                    )
                ]
            ),
        )
        for membership in ("confirmed", "superseded", "unknown"):
            resolve = AsyncMock(return_value=membership)
            with (
                patch.object(probe, "_capture", AsyncMock(return_value=current)),
                patch.object(probe, "_adapter", AsyncMock(return_value=object())),
                patch.object(pods, "owned_pods", AsyncMock(return_value=[pod])),
                patch.object(manifests, "verify_running_manifest", resolve),
            ):
                r = await probe.probe_deployment(None, None, ex, verification)
            resolve.assert_awaited_once()
            expected = {
                "confirmed": "healthy",
                "superseded": "superseded" if pinned else "unhealthy",
                "unknown": "unknown" if pinned else "healthy",
            }[membership]
            print(("pinned" if pinned else "tag"), membership, r["outcome"], flush=True)
            assert r["outcome"] == expected, r


asyncio.run(main())
