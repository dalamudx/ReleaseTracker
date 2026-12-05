"""Record what the released adapter passes to the Kubernetes client. No network or cluster is used."""

import asyncio, json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.services.deployment_version_evidence import FORCE_IMAGE_UPDATES
from releasetracker.services.deployment_plan import MANAGED_MARKERS


async def main():
    result = []
    for label, kind, policy, target, uid, rv, change in [
        ("different-tag", "Deployment", "IfNotPresent", "nginx:2", "uid-a", "11", True),
        ("stateful", "StatefulSet", "Always", "nginx:2", "uid-b", "12", True),
        ("daemon", "DaemonSet", "IfNotPresent", "nginx:2", "uid-c", "13", True),
        (
            "same-artifact",
            "Deployment",
            "IfNotPresent",
            "nginx:1",
            "uid-a",
            "14",
            False,
        ),
        ("republished", "Deployment", "IfNotPresent", "nginx:1", "uid-a", "15", True),
        ("never-pull", "Deployment", "Never", "nginx:1", "uid-a", "16", True),
        ("different-tag-never", "Deployment", "Never", "nginx:2", "uid-a", "17", True),
        ("missing-uid", "Deployment", "IfNotPresent", "nginx:2", "", "18", True),
        ("missing-rv", "Deployment", "IfNotPresent", "nginx:2", "uid-a", "", True),
        ("missing-service", "Deployment", "Always", "nginx:2", "uid-a", "19", True),
    ]:
        sent = []
        meta = {
            "uid": uid,
            "resourceVersion": rv,
            "name": "fixture",
            "namespace": "allowed",
            "generation": 1,
        }
        observed = {
            "apiVersion": "apps/v1",
            "kind": kind,
            "metadata": meta,
            "spec": {
                "template": {
                    "spec": {
                        "containers": [
                            {"name": "sidecar", "image": "haproxy:1"},
                            {
                                "name": "web",
                                "image": "nginx:1",
                                "imagePullPolicy": policy,
                            },
                        ]
                    }
                }
            },
        }
        images = {
            c["name"]: c["image"]
            for c in observed["spec"]["template"]["spec"]["containers"]
        }
        name = "absent" if label == "missing-service" else "web"
        ref = {
            "mode": "kubernetes_workload",
            "namespace": "allowed",
            "kind": kind,
            "name": "fixture",
        }
        markers = {
            "releasetracker.io/managed-by": "fixture",
            "releasetracker.io/target-id": "workload",
            "releasetracker.io/schema": "1",
            "releasetracker.io/deployment-id": "100",
        }

        def submit(n, ns, body):
            assert n == "fixture" and ns == "allowed"
            sent.append(body)
            return SimpleNamespace(spec=observed["spec"], metadata=meta)

        api = SimpleNamespace(
            patch_namespaced_deployment=submit,
            patch_namespaced_stateful_set=submit,
            patch_namespaced_daemon_set=submit,
        )
        adapter = KubernetesRuntimeAdapter(
            RuntimeConnectionConfig(
                name="fixture",
                type="kubernetes",
                config={"in_cluster": True, "namespace": "allowed"},
            ),
            apps_api=api,
        )
        force = FORCE_IMAGE_UPDATES.set(frozenset({name}) if change else frozenset())
        mark = MANAGED_MARKERS.set(markers)
        issue = False
        try:
            with (
                patch.object(
                    adapter,
                    "fetch_workload_service_images",
                    AsyncMock(return_value=images),
                ),
                patch(
                    "releasetracker.services.deployment_diff.verify_update_state",
                    AsyncMock(return_value={"workload": {"metadata": meta}}),
                ),
            ):
                await adapter.update_workload_services(
                    ref, {name: target} if change else {}
                )
        except ValueError:
            issue = True
        finally:
            FORCE_IMAGE_UPDATES.reset(force)
            MANAGED_MARKERS.reset(mark)
        assert issue == (label in {"missing-uid", "missing-rv", "missing-service"})
        result.append(
            dict(
                label=label,
                observed=observed,
                service=name,
                image=target,
                same=not change,
                markers=markers,
                issue=issue,
                body=sent[0] if sent else None,
            )
        )
    print(json.dumps(result))


asyncio.run(main())
