"""Read released derived probe targets without contacting a business runtime."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import patch

from releasetracker.config import RuntimeConnectionConfig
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
    for mode, cls in [
        ("helm_release", KubernetesRuntimeAdapter),
        ("kubernetes_workload", KubernetesRuntimeAdapter),
        ("portainer_stack", PortainerRuntimeAdapter),
    ]:
        try:
            await cls.resolve_probe_hosts(
                object(), {"mode": mode}, services=None, default_port=8080
            )
        except NotImplementedError:
            continue
        raise AssertionError(f"unexpected resolver: {mode}")
    print(json.dumps(rows))


asyncio.run(main())
