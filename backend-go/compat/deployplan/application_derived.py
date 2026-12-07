"""Read released derived probe targets without contacting a business runtime."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch

from releasetracker.config import HealthCheckProfile, RuntimeConnectionConfig
from releasetracker.services.deployment_readiness import DeploymentReadiness
from releasetracker.executors.docker import DockerRuntimeAdapter
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.executors.portainer import PortainerRuntimeAdapter


async def main():
    rows = []
    for kind, cls in [
        ("docker", DockerRuntimeAdapter),
        ("podman", PodmanRuntimeAdapter),
    ]:
        adapter = cls(
            RuntimeConnectionConfig(
                name="fixture", type=kind, config={"socket": "unix:///isolated"}
            ),
            client=object(),
        )
        for label, network, port in [
            (
                "bridge",
                {
                    "Networks": {"bridge": {"IPAddress": "192.0.2.7"}},
                    "Ports": {"80/tcp": [{"HostPort": "8080"}]},
                },
                80,
            ),
            ("flat", {"IPAddress": "192.0.2.8"}, 443),
            ("published", {"Ports": {"80/tcp": [{"HostPort": "8080"}]}}, 80),
            ("missing", {"Ports": {"80/tcp": [{"HostPort": "8080"}]}}, 81),
            ("no-port", {"IPAddress": "192.0.2.8"}, None),
            (
                "network-order",
                {
                    "Networks": {
                        "z": {"IPAddress": "192.0.2.9"},
                        "a": {"IPAddress": "192.0.2.8"},
                    }
                },
                8080,
            ),
            (
                "port-order",
                {"Ports": {"80/tcp": [{"HostPort": "8081"}, {"HostPort": "8080"}]}},
                80,
            ),
        ]:
            with patch.object(
                adapter,
                "_get_container",
                return_value=SimpleNamespace(attrs={"NetworkSettings": network}),
            ):
                try:
                    hosts = await adapter.resolve_probe_hosts(
                        {"mode": "container", "container_id": "a" * 64},
                        default_port=port,
                        services=None,
                    )
                    [(host, resolved)] = [(h.host, h.port) for h in hosts]
                except ValueError:
                    host, resolved = "", None
                rows.append(
                    dict(
                        name=f"{kind}/{label}",
                        network=network,
                        configured=port,
                        host=host,
                        port=resolved,
                    )
                )
    samples = []
    for mode, kind, cls in [
        ("helm_release", "kubernetes", KubernetesRuntimeAdapter),
        ("kubernetes_workload", "kubernetes", KubernetesRuntimeAdapter),
        ("portainer_stack", "portainer", PortainerRuntimeAdapter),
        ("docker_compose", "docker", DockerRuntimeAdapter),
        ("docker_compose", "podman", PodmanRuntimeAdapter),
    ]:
        adapter = object.__new__(cls)
        ref = {
            "mode": mode,
            "namespace": "fixture",
            "kind": "Deployment",
            "name": "fixture",
            "project": "fixture",
        }
        store = SimpleNamespace(
            get_runtime_connection=AsyncMock(
                return_value=SimpleNamespace(credential_id=None)
            )
        )
        observer = DeploymentReadiness(
            store, SimpleNamespace(_get_adapter=lambda *_: adapter), None
        )
        for strategy in ["http", "tcp"] + (
            ["auto"] if mode != "docker_compose" else []
        ):
            states = (
                ["ready", "deadline"]
                if mode == "kubernetes_workload" and strategy == "auto"
                else ["ready"]
            )
            for state in states:
                args = {
                    "strategy": strategy,
                    "attempt_timeout_seconds": 1,
                    "interval_seconds": 1,
                    "probe_window_seconds": 5,
                }
                if strategy in ("http", "tcp"):
                    args[strategy] = {"port": 8080, "host": "unused.invalid"}
                    if strategy == "http":
                        args[strategy]["path"] = "/"
                profile = HealthCheckProfile(**args)
                executor = SimpleNamespace(
                    id=1,
                    runtime_type=kind,
                    runtime_connection_id=1,
                    target_ref=ref,
                    health_check=profile,
                )
                native = {"outcome": "healthy", "services": []}
                status = {
                    "observedGeneration": 2,
                    "readyReplicas": 1,
                    "conditions": [
                        {
                            "type": "Progressing",
                            "reason": "NewReplicaSetAvailable"
                            if state == "ready"
                            else "ProgressDeadlineExceeded",
                        }
                    ],
                }
                workload = {
                    "metadata": {"generation": 2},
                    "status": status,
                    "spec": {"replicas": 1},
                }
                with patch.object(
                    KubernetesRuntimeAdapter, "_get_workload", return_value=workload
                ):
                    want = await observer._supplement(
                        executor, {"run_id": 1}, native, 2
                    )
                samples.append(
                    dict(
                        mode=mode,
                        kind=kind,
                        profile=profile.model_dump(mode="json"),
                        native=native,
                        state=state,
                        want=want,
                    )
                )
    print(json.dumps({"endpoints": rows, "samples": samples}))


asyncio.run(main())
