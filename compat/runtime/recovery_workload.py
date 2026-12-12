"""Record the released Kubernetes recovery adapter's submitted body or refusal. Only the API and post-submit polling are mocked."""

import asyncio
import copy
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.executors import kubernetes_artifact_evidence as proof
from releasetracker.executors import kubernetes_recovery as recovery


async def main():
    out = []
    for case in (
        "legacy",
        "legacy-no-scope",
        "full",
        "full-stateful",
        "full-daemon",
        "captured-tag",
        "tampered-binding",
        "init-not-proven",
        "wrong-repo",
        "repinned",
        "old-uid",
        "other-name",
        "other-namespace",
        "no-rv",
        "zero-replicas",
        "paused",
        "partition",
        "on-delete",
        "selector",
        "claim",
        "index-mismatch",
        "duplicate-init",
        "mutable-only",
        "missing-service",
        "full-removed-service",
    ):
        kind = (
            "StatefulSet"
            if case in ("full-stateful", "partition", "claim")
            else "DaemonSet"
            if case in ("full-daemon", "on-delete")
            else "Deployment"
        )
        ref = {
            "mode": "kubernetes_workload",
            "namespace": "fixture",
            "kind": kind,
            "name": "fixture",
        }
        a = "registry.example:5443/team/nginx@sha256:" + "1" * 64
        b = "registry.example:5443/team/init@sha256:" + "2" * 64
        spec = {
            "replicas": 2,
            "selector": {"matchLabels": {"app": "fixture"}},
            "template": {
                "metadata": {"annotations": {"info": "测试\n💧"}},
                "spec": {
                    "containers": [
                        {
                            "name": "web",
                            "image": a,
                            "env": [{"name": "PRIVATE", "value": "fixture-only"}],
                        }
                    ],
                    "initContainers": [{"name": "init", "image": b}],
                },
            },
        }
        old = {"uid": "one", "generation": 3, "resourceVersion": "10"}
        new = {**old, "generation": 4, "resourceVersion": "12"}
        live = copy.deepcopy(spec)
        live["template"]["spec"]["containers"][0]["image"] = (
            "registry.example:5443/team/nginx:new"
        )
        images = {"web": a}
        snap = {
            **ref,
            "runtime_type": "kubernetes",
            "workload": {"metadata": old, "api_spec": spec},
            "containers": images,
            "recovery_scope": "workload_spec",
        }
        if case.startswith("legacy") or case in ("mutable-only", "missing-service"):
            snap["recovery_scope"] = "container_images"
        if case == "legacy-no-scope":
            del snap["recovery_scope"]
        if case in (
            "captured-tag",
            "tampered-binding",
            "init-not-proven",
            "wrong-repo",
            "repinned",
        ):
            if case != "repinned":
                images["web"] = spec["template"]["spec"]["containers"][0]["image"] = (
                    "registry.example:5443/team/nginx:old"
                )
                spec["template"]["spec"]["initContainers"][0]["image"] = (
                    "registry.example:5443/team/init:old"
                )
            evidence = {
                "status": "verified",
                "schema": 1,
                "binding": proof.binding(snap),
                "images": {"containers": {"web": a}, "initContainers": {"init": b}},
            }
            snap["artifact_evidence"] = evidence
            if case == "tampered-binding":
                spec["replicas"] = 1
            if case == "init-not-proven":
                del evidence["images"]["initContainers"]["init"]
            if case == "wrong-repo":
                evidence["images"]["containers"]["web"] = b
            if case == "repinned":
                evidence["images"]["containers"]["web"] = a.replace("1" * 64, "3" * 64)
        if case == "old-uid":
            new["uid"] = "two"
        if case == "other-name":
            snap["name"] = "other"
        if case == "other-namespace":
            snap["namespace"] = "other"
        if case == "no-rv":
            del new["resourceVersion"]
        if case == "zero-replicas":
            live["replicas"] = 0
        if case == "paused":
            spec["paused"] = True
        if case == "partition":
            live["updateStrategy"] = {"rollingUpdate": {"partition": 1}}
        if case == "on-delete":
            live["updateStrategy"] = {"type": "OnDelete"}
        if case == "selector":
            live["selector"] = {"matchLabels": {"app": "other"}}
        if case == "claim":
            live["volumeClaimTemplates"] = [{"metadata": {"name": "added"}}]
        if case == "index-mismatch":
            images["web"] = b
        if case == "duplicate-init":
            spec["template"]["spec"]["initContainers"][0]["name"] = "web"
        if case == "mutable-only":
            images["web"] = "registry.example:5443/team/nginx:old"
        if case in ("missing-service", "full-removed-service"):
            live["template"]["spec"]["containers"] = [{"name": "new", "image": a}]
        observed = {
            "kind": kind,
            "metadata": new,
            "containers": live["template"]["spec"]["containers"],
            "spec": live,
            "api_spec": live,
        }
        sent = []

        def submit(name, ns, body):
            assert (name, ns) == ("fixture", "fixture")
            sent.append(body)
            return object()

        api = SimpleNamespace(
            **{
                "patch_namespaced_" + key: submit
                for key in ("deployment", "stateful_set", "daemon_set")
            }
        )
        adapter = KubernetesRuntimeAdapter(
            RuntimeConnectionConfig(
                name="fixture",
                type="kubernetes",
                config={"in_cluster": True, "namespace": "fixture"},
            ),
            apps_api=api,
        )
        with (
            patch.object(adapter, "_get_workload", return_value=observed),
            patch.object(recovery, "verify_rollout", AsyncMock()),
        ):
            try:
                await adapter.recover_workload_from_snapshot(ref, copy.deepcopy(snap))
            except ValueError:
                assert not sent
        expected = case in (
            "legacy",
            "legacy-no-scope",
            "full",
            "full-stateful",
            "full-daemon",
            "captured-tag",
            "full-removed-service",
        )
        assert bool(sent) == expected, case
        out.append(
            dict(
                label=case,
                ref=ref,
                snapshot=snap,
                live={
                    "apiVersion": "apps/v1",
                    "kind": kind,
                    "metadata": {**new, "namespace": "fixture", "name": "fixture"},
                    "spec": live,
                },
                body=sent[0] if sent else None,
            )
        )
    print(json.dumps(out))


asyncio.run(main())
