"""Observe the released outbound destination policy; DNS answers are local fixtures."""

import asyncio
import json
import socket
from unittest.mock import AsyncMock, patch

from releasetracker.services.outbound_http import (
    OutboundHTTPError,
    validate_outbound_url,
)


async def main():
    rows = []

    async def case(
        answers,
        *,
        scheme="https",
        host="service.example",
        port=443,
        policy="",
        verify=True,
    ):
        store = AsyncMock()
        store.get_setting.return_value = policy
        infos = [
            (
                socket.AF_INET6 if ":" in a else socket.AF_INET,
                socket.SOCK_STREAM,
                0,
                "",
                (a, port),
            )
            for a in answers
        ]
        with patch.object(
            asyncio.get_running_loop(), "getaddrinfo", AsyncMock(return_value=infos)
        ):
            try:
                dest = await validate_outbound_url(
                    f"{scheme}://{host}:{port}/health",
                    settings_store=store if verify else None,
                )
                ok = True
                assert dest.addresses[0] == answers[0]
            except (ValueError, OutboundHTTPError):
                ok = False
        rows.append(
            dict(
                answers=answers,
                scheme=scheme,
                host=host,
                port=port,
                policy=policy,
                verify=verify,
                ok=ok,
                reads=store.get_setting.await_count,
            )
        )

    for a in "0.0.0.0 10.0.0.1 100.64.0.1 127.0.0.1 169.254.169.254 172.16.0.1 192.0.0.1 192.0.0.9 192.0.0.10 192.0.2.1 192.168.0.1 198.18.0.1 198.51.100.1 203.0.113.1 224.0.0.1 240.0.0.1 168.63.129.16 8.8.8.8 ::1 fe80::1 fd00::1 ff00::1 2001:db8::1 2002::1 2001:1::1 2001:3::1 2001:20::1 2606:4700::1 3fff::1".split():
        await case([a])
    for cidr in (
        "198.18.0.0/24",
        "127.0.0.0/8",
        "0.0.0.0/0",
        "168.63.129.0/24",
        "fe80::/10",
        "::ffff:0:0/96",
        "198.18.0.2/24",
        "bad",
    ):
        await case(["198.18.0.3"], policy=cidr)
    await case(["8.8.8.8", "10.0.0.1"])
    await case(["8.8.8.8", "1.1.1.1"])
    await case(["198.18.0.3"], verify=False, policy="198.18.0.0/24")
    await case(["198.18.0.3"], scheme="http", port=8080, policy="198.18.0.0/24")
    await case(["198.18.0.3"], host="198.18.0.3", policy="198.18.0.0/24")
    await case(["8.8.8.8"], port=80)
    await case(["8.8.8.8"], host="metadata.google.internal")
    print(json.dumps(rows))


asyncio.run(main())
