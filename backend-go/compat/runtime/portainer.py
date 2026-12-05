"""Record only synthetic endpoint discovery HTTP and public results. No runtime mutation."""

import asyncio
import json
from dataclasses import asdict
from pathlib import Path
from unittest.mock import patch
import httpx
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.portainer import PortainerRuntimeAdapter


async def main():
    result = []
    make_client = httpx.AsyncClient
    entries = [
        None,
        {},
        {"Id": 2, "Name": " zulu ", "Type": 3, "Status": 1},
        {"id": " 3 ", "name": "ALPHA", "groupName": " cluster ", "status": " down "},
        {"Id": 0, "id": 4, "name": "alpha", "GroupName": "group"},
        {"Id": -1, "Name": "bad"},
        {"Id": 9, "Name": "  "},
        {"Id": 1, "Name": "same", "Type": None, "type": 5},
    ]
    for label, steps in [
        ("mixed", [(200, entries)]),
        ("empty", [(200, [])]),
        ("shape", [(200, {})]),
        ("auth", [(403, {"secret": "fixture-response"})]),
        ("connect", [("connect", None)]),
        ("retry", [("timeout", None), (200, entries)]),
        ("unavailable", [(503, {})]),
        ("missing", [(404, {})]),
    ]:
        calls = []

        def respond(req):
            assert req.headers.get("X-API-Key") == "fixture-key" and req.method == "GET"
            calls.append(str(req.url))
            status, body = steps[len(calls) - 1]
            if status == "timeout":
                raise httpx.ReadTimeout("fixture-timeout", request=req)
            if status == "connect":
                raise httpx.ConnectError("fixture-transport", request=req)
            return httpx.Response(status, json=body)

        cfg = RuntimeConnectionConfig(
            name="test",
            type="portainer",
            credential_id=2,
            config={"base_url": "https://fixture.invalid/prefix/", "endpoint_id": 1},
            secrets={"api_key": " fixture-key "},
        )
        adapter = PortainerRuntimeAdapter(cfg)
        items = None
        with patch(
            "httpx.AsyncClient",
            side_effect=lambda **kw: make_client(
                transport=httpx.MockTransport(respond), **kw
            ),
        ):
            try:
                items = [asdict(x) for x in await adapter.discover_endpoints()]
            except Exception:
                assert label in {"connect", "shape", "auth", "unavailable", "missing"}
            finally:
                await adapter.close()
        assert len(calls) == len(steps)
        result.append(dict(label=label, steps=steps, calls=calls, items=items))
    Path("/replay/portainer.json").write_text(json.dumps(result))
    print(f"{len(result)} released Portainer endpoint conversations")


asyncio.run(main())
