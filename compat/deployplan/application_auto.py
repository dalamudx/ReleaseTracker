"""Exercise released auto probe selection with inspect fixtures and isolated loopback listeners."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import patch

from releasetracker.config import HealthCheckProfile, RuntimeConnectionConfig
from releasetracker.executors.docker import DockerRuntimeAdapter
from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.executors.health_check.auto_probe import AutoProbe


async def main():
    rows = []
    hits = []

    def opened(_reader, writer):
        hits.append(writer.get_extra_info("sockname")[1])
        writer.close()

    api = await asyncio.start_server(opened, "127.0.0.1", 0)
    worker = await asyncio.start_server(opened, "127.0.0.1", 0)
    async with api, worker:
        a, w = [server.sockets[0].getsockname()[1] for server in (api, worker)]

        def container(*ports, health=False):
            state = {"Running": True, "Status": "running"}
            if health:
                state["Health"] = {"Status": "healthy"}
            return SimpleNamespace(
                attrs={
                    "State": state,
                    "RestartCount": 0,
                    "NetworkSettings": {
                        "Ports": {
                            "80/tcp": [
                                {"HostIp": "127.0.0.1", "HostPort": str(port)}
                                for port in ports
                            ]
                        }
                    },
                }
            )

        for runtime, cls in [
            ("docker", DockerRuntimeAdapter),
            ("podman", PodmanRuntimeAdapter),
        ]:
            adapter = cls(
                RuntimeConnectionConfig(
                    name="fixture",
                    type=runtime,
                    config={"socket": "tcp://127.0.0.1:2376"},
                ),
                client=object(),
            )
            for label, members, services, selected, category, expected in [
                (
                    "bound",
                    {"api": [container(a)], "worker": [container(w)]},
                    ["api"],
                    "host_port_tcp",
                    "ok",
                    [a],
                ),
                (
                    "all",
                    {"worker": [container(w)], "api": [container(a)]},
                    None,
                    "host_port_tcp",
                    "ok",
                    [a, w],
                ),
                (
                    "same-port",
                    {"api": [container(a, a)]},
                    ["api"],
                    "host_port_tcp",
                    "ok",
                    [a],
                ),
                (
                    "ambiguous",
                    {"api": [container(a, w)]},
                    ["api"],
                    "host_port_tcp",
                    "host_unresolvable",
                    [],
                ),
                (
                    "replicas",
                    {"api": [container(a), container(w)]},
                    ["api"],
                    "host_port_tcp",
                    "host_unresolvable",
                    [],
                ),
                (
                    "native",
                    {"api": [container(a, health=True)], "worker": [container(w)]},
                    ["api"],
                    "runtime_native_healthcheck",
                    "ok",
                    [],
                ),
                (
                    "no-port",
                    {"api": [container()]},
                    ["api"],
                    "runtime_native_fallback",
                    "ok",
                    [],
                ),
            ]:
                hits.clear()
                profile = HealthCheckProfile(
                    strategy="auto",
                    attempt_timeout_seconds=2,
                    interval_seconds=1,
                    probe_window_seconds=5,
                    services=services,
                )
                target = {"mode": "docker_compose", "project": "fixture"}
                with patch.object(
                    adapter, "_find_compose_service_containers", return_value=members
                ):
                    result = await AutoProbe().attempt(
                        SimpleNamespace(
                            executor_config=SimpleNamespace(
                                runtime_type=runtime,
                                target_ref=target,
                                health_check=profile,
                            ),
                            adapter=adapter,
                            baseline={},
                        )
                    )
                await asyncio.sleep(0)
                got = result.detail["auto"]["selected"], result.error_category, hits
                assert got == (selected, category, expected), (runtime, label, got)
                rows.append(
                    {
                        "name": f"{runtime}/{label}",
                        "members": {
                            s: [c.attrs for c in cs] for s, cs in members.items()
                        },
                        "services": services,
                        "selected": got[0],
                        "category": got[1],
                        "ports": list(hits),
                    }
                )
    print(json.dumps(rows))


asyncio.run(main())
