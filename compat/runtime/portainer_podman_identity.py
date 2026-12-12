"""Compute released identity using only captured responses from the disposable CE endpoint."""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

from releasetracker.executors import portainer_identity


async def main():
    root = Path("/replay")
    route = json.loads((root / "route.json").read_bytes())
    endpoint = route["Id"]
    prefix = f"/api/endpoints/{endpoint}"

    async def read(method, path, **kwargs):
        assert method == "GET"
        return {
            prefix: route,
            prefix + "/docker/version": json.loads(
                (root / "version.json").read_bytes()
            ),
        }[path]

    adapter = SimpleNamespace(
        _runtime_base_url=lambda: (root / "base").read_text(),
        _runtime_endpoint_id=lambda: endpoint,
        _request_json=read,
    )
    value = await portainer_identity.read(
        adapter,
        {"endpoint_id": endpoint},
        json.loads((root / "info.json").read_bytes()),
    )
    assert value.startswith("podman-compat-v1:")
    print(value)


asyncio.run(main())
