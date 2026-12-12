"""Compare the released observer supplement over actual private loopback TCP handshakes."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock

from releasetracker.config import HealthCheckProfile
from releasetracker.services.deployment_readiness import DeploymentReadiness


async def main():
    server = await asyncio.start_server(lambda _, w: w.close(), "127.0.0.1", 0)
    async with server:
        profile = HealthCheckProfile(
            strategy="manual_tcp",
            tcp={"host": "127.0.0.1", "port": server.sockets[0].getsockname()[1]},
            attempt_timeout_seconds=1,
            interval_seconds=1,
            probe_window_seconds=5,
        )
        executor = SimpleNamespace(
            id=1, runtime_connection_id=1, health_check=profile, target_ref={}
        )
        store = SimpleNamespace(
            get_runtime_connection=AsyncMock(
                return_value=SimpleNamespace(credential_id=None)
            )
        )
        scheduler = SimpleNamespace(_get_adapter=lambda *_: None)
        observer = DeploymentReadiness(store, scheduler, None)
        sample = {
            "outcome": "healthy",
            "pod_stability": "same",
            "services": [{"service": "api", "status": "healthy"}],
        }
        results = {}
        for case in ("open", "closed", "pending", "unhealthy"):
            if case == "closed":
                server.close()
                await server.wait_closed()
            if case in {"pending", "unhealthy"}:
                sample["outcome"] = case
            results[case] = await observer._supplement(
                executor, {"run_id": 1}, dict(sample), 2
            )
        print(json.dumps(results))


asyncio.run(main())
