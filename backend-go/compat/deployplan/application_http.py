"""Exercise released manual HTTP checks in an isolated namespace without a default route."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock

from releasetracker.config import HealthCheckProfile
from releasetracker.services.deployment_readiness import DeploymentReadiness


async def serve(reader, writer):
    try:
        head = await reader.readuntil(b"\r\n\r\n")
        method, path, _ = head.split(b"\r\n", 1)[0].split()
        assert b"x-probe: isolated" in head.lower()
        status, body = {
            b"/ok": (200, b"ready:42"),
            b"/failed": (503, b""),
            b"/redirect": (302, b""),
            b"/long": (200, ("界" * 8192 + "ready").encode()),
            b"/invalid": (200, b"\xff\xff"),
        }[path]
        writer.write(
            f"HTTP/1.1 {status} Test\r\nContent-Length: {len(body)}\r\nConnection: close\r\n\r\n".encode()
        )
        if method != b"HEAD":
            writer.write(body)
        await writer.drain()
    finally:
        writer.close()
        await writer.wait_closed()


async def main():
    server = await asyncio.start_server(serve, "11.0.0.1", 8080)
    store = SimpleNamespace(
        get_runtime_connection=AsyncMock(
            return_value=SimpleNamespace(credential_id=None)
        )
    )
    observer = DeploymentReadiness(
        store, SimpleNamespace(_get_adapter=lambda *_: None), None
    )
    cases = []
    async with server:
        for path, extra, native in [
            ("/ok", {}, "healthy"),
            ("/failed", {}, "healthy"),
            ("/failed", {"expected_status_codes": [503]}, "healthy"),
            ("/ok", {"expected_body_regex": r"(?<=ready:)\d+"}, "healthy"),
            ("/ok", {"expected_body_regex": "absent"}, "healthy"),
            ("/long", {"expected_body_regex": "ready"}, "healthy"),
            ("/invalid", {"expected_body_regex": "^��$"}, "healthy"),
            ("/ok", {"method": "HEAD", "expected_body_regex": "^$"}, "healthy"),
            ("/redirect", {}, "healthy"),
            ("/ok", {"host": "127.0.0.1"}, "healthy"),
            ("/ok", {"port": None}, "healthy"),
            ("/unused", {}, "pending"),
            ("/unused", {}, "unhealthy"),
        ]:
            profile = HealthCheckProfile(
                strategy="manual_http",
                http={
                    "path": path,
                    "host": "11.0.0.1",
                    "port": 8080,
                    "headers": {"X-Probe": "isolated"},
                    **extra,
                },
                attempt_timeout_seconds=2,
                interval_seconds=1,
                probe_window_seconds=5,
            )
            executor = SimpleNamespace(
                id=1, runtime_connection_id=1, health_check=profile, target_ref={}
            )
            sample = {
                "outcome": native,
                "services": [{"service": "api", "status": native}],
            }
            want = await observer._supplement(executor, {"run_id": 1}, dict(sample), 3)
            cases.append(
                {
                    "profile": profile.model_dump(mode="json"),
                    "native": sample,
                    "want": want,
                }
            )
    print(json.dumps(cases))


asyncio.run(main())
