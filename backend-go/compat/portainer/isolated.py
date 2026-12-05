"""Exercise Go Stack update and immutable recovery only inside the temporary Portainer/DinD fixture."""

import asyncio
import json
import os
from pathlib import Path
import secrets
import shutil
import sys
import tempfile
from unittest.mock import patch

from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.portainer import PortainerRuntimeAdapter
from releasetracker.executors import portainer_recovery

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "backend/tests"))
import real_portainer_fixture as fixture  # noqa: E402 - load only the local isolated fixture


async def run(work):
    # Same immutable DinD image as the released acceptance fixture, using its original registry.
    docker = "docker.io/library/docker@" + fixture.DIND_IMAGE.split("@")[1]
    # Keep a slow public registry pull outside the fixture's shorter daemon-start timeout.
    await fixture.podman("pull", docker, timeout=300)
    with patch.object(fixture, "DIND_IMAGE", docker):
        async with fixture.isolated_portainer() as owned:
            api = owned.api
            password = secrets.token_urlsafe(32)
            auth = {"Username": "rt-admin", "Password": password}
            r = await api.post("/api/users/admin/init", json=auth)
            r.raise_for_status()
            user = r.json()["Id"]
            r = await api.post("/api/auth", json=auth)
            r.raise_for_status()
            api.headers["Authorization"] = "Bearer " + r.json()["jwt"]
            r = await api.post(
                f"/api/users/{user}/tokens",
                json={"Description": "fixture", "Password": password},
            )
            r.raise_for_status()
            key = r.json().get("rawAPIKey") or r.json()["RawAPIKey"]
            r = await api.post(
                "/api/endpoints",
                files={
                    "Name": (None, "rt-owned-dind"),
                    "EndpointCreationType": (None, "1"),
                    "URL": (None, "unix:///var/run/docker.sock"),
                },
            )
            r.raise_for_status()
            endpoint = r.json()["Id"]
            images = {"api": fixture.OLD_IMAGE, "worker": fixture.NEW_IMAGE}
            compose = "services:\n" + "".join(
                f'  {name}:\n    image: {image}\n    command: ["sleep", "infinity"]\n    stop_grace_period: 1s\n'
                for name, image in images.items()
            )
            r = await api.post(
                "/api/stacks/create/standalone/string",
                params={"endpointId": endpoint},
                json={"Name": "rt-owned-stack", "StackFileContent": compose, "Env": []},
            )
            r.raise_for_status()
            stack = r.json()["Id"]
            adapter = PortainerRuntimeAdapter(
                RuntimeConnectionConfig(
                    id=1,
                    name="fixture",
                    type="portainer",
                    credential_id=1,
                    config={"base_url": owned.base_url, "endpoint_id": endpoint},
                    secrets={"api_key": key},
                )
            )
            ref = {
                "stack_name": "rt-owned-stack",
                "endpoint_id": endpoint,
                "stack_id": stack,
                "stack_type": "standalone",
                "mode": "portainer_stack",
            }
            try:
                await fixture.wait_native_stack(adapter, ref, images)
                expected = await portainer_recovery.capture(adapter, ref, compose)
                await portainer_recovery.preflight(adapter, ref, expected)
                (work / "fixture.json").write_text(
                    json.dumps(
                        dict(
                            base=owned.base_url,
                            key=key,
                            endpoint=endpoint,
                            stack=stack,
                            expected=expected,
                        )
                    )
                )
                (work / "fixture.json").chmod(0o600)
                proc = await asyncio.create_subprocess_exec(
                    "go",
                    "test",
                    "-mod=readonly",
                    "./internal/adapter/runtimeprobe",
                    "-run",
                    "^TestOwnedPortainerNative$",
                    "-v",
                    "-count=1",
                    cwd=ROOT / "backend-go",
                    env={**os.environ, "RT_PORTAINER_DIR": str(work)},
                )
                assert await proc.wait() == 0
                # Independently confirm native containers after the Go restore, not only the Portainer response.
                await fixture.wait_native_stack(
                    adapter,
                    ref,
                    images,
                    {s: e["image_id"] for s, e in expected["services"].items()},
                )
                assert (
                    await adapter.fetch_stack_file(endpoint_id=endpoint, stack_id=stack)
                    == compose
                )
            finally:
                await adapter.close()


def main():
    if os.environ.get("RT_RUN_REAL_PORTAINER_TESTS") != "1":
        raise SystemExit("requires explicit RT_RUN_REAL_PORTAINER_TESTS=1")
    binary = shutil.which("podman")
    assert binary and Path(binary).is_absolute()
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="pi-task.", dir="/data/temp") as d:
        work = Path(d)
        tool = work / "podman"
        tool.write_text(
            '#!/bin/sh\nexec "$RT_PODMAN_BIN" --root "$RT_GRAPH/graph" --runroot "$RT_GRAPH/run" --tmpdir "$RT_GRAPH/libpod" --events-backend none "$@"\n'
        )
        tool.chmod(0o700)
        os.environ.update(
            TMPDIR=d,
            TMP=d,
            TEMP=d,
            RT_GRAPH=d,
            RT_PODMAN_BIN=binary,
            PATH=d + os.pathsep + os.environ["PATH"],
        )
        asyncio.run(run(work))


if __name__ == "__main__":
    main()
