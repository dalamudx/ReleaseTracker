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


async def partial_pull(owned, api, adapter, endpoint):
    """Measure whether a stack-wide pull can move a service absent from the requested update."""

    async def docker(*args):
        return (
            await fixture.podman(
                "exec", owned.engine_name, "docker", *args, timeout=240
            )
        ).stdout.strip()

    # The private registry and its published port are inside this new DinD daemon, never on the host.
    await docker(
        "run",
        "-d",
        "--name",
        "fixture-registry",
        "-p",
        "127.0.0.1:5000:5000",
        "docker.m.daocloud.io/library/registry:2.8.3",
    )
    alias = "127.0.0.1:5000/test/held:1.0"
    await docker("tag", fixture.OLD_IMAGE, alias)
    await docker("push", alias)
    compose = (
        "services:\n  held:\n    image: "
        + alias
        + '\n    command: ["sleep", "infinity"]\n  selected:\n    image: '
        + fixture.OLD_IMAGE
        + '\n    command: ["sleep", "infinity"]\n'
    )
    r = await api.post(
        "/api/stacks/create/standalone/string",
        params={"endpointId": endpoint},
        json={"Name": "rt-partial-stack", "StackFileContent": compose, "Env": []},
    )
    r.raise_for_status()
    ref = {
        "mode": "portainer_stack",
        "endpoint_id": endpoint,
        "stack_id": r.json()["Id"],
        "stack_name": "rt-partial-stack",
        "stack_type": "standalone",
    }
    base = {"held": alias, "selected": fixture.OLD_IMAGE}
    await fixture.wait_native_stack(adapter, ref, base)
    old = (await portainer_recovery.capture(adapter, ref, compose))["services"]["held"][
        "image_id"
    ]
    new = await docker("image", "inspect", "--format", "{{.Id}}", fixture.NEW_IMAGE)
    assert new != old
    # Publish new bytes without moving the daemon's local alias: a writer pushes, resets its local tag, then leaves both running containers untouched.
    await docker("tag", fixture.NEW_IMAGE, alias)
    await docker("push", alias)
    await docker("tag", fixture.OLD_IMAGE, alias)
    assert await docker("image", "inspect", "--format", "{{.Id}}", alias) == old
    result = await adapter.update_stack_services(ref, {"selected": fixture.NEW_IMAGE})
    assert result.updated_services == ["selected"]
    base["selected"] = fixture.NEW_IMAGE
    await fixture.wait_native_stack(adapter, ref, base)
    file = await adapter.fetch_stack_file(
        endpoint_id=endpoint, stack_id=ref["stack_id"]
    )
    after = (await portainer_recovery.capture(adapter, ref, file))["services"]

    async def version(service):
        ids = await docker(
            "ps",
            "--filter",
            "label=com.docker.compose.project=rt-partial-stack",
            "--filter",
            "label=com.docker.compose.service=" + service,
            "--format",
            "{{.ID}}",
        )
        assert len(ids.splitlines()) == 1
        return await docker("exec", ids, "cat", "/etc/alpine-release")

    before = "3.20."
    wanted = "3.21."
    moved = after["held"]["image_id"] != old
    print(
        "Native IDs before/selected/held:",
        old,
        after["selected"]["image_id"],
        after["held"]["image_id"],
        flush=True,
    )
    assert (await version("selected")).startswith(wanted)
    assert (await version("held")).startswith(wanted if moved else before)
    print(
        "Partial Stack PUT: selected service changed; unselected service moved:",
        moved,
        flush=True,
    )

    assert moved, "Portainer did not reproduce the Stack-wide pull"
    # Repeat without a global pull, with the held tag's local alias now pointing at the old image.
    await docker("tag", fixture.OLD_IMAGE, alias)
    reverse = file.replace(fixture.NEW_IMAGE, fixture.OLD_IMAGE)
    assert reverse != file
    rep = await api.put(
        f"/api/stacks/{ref['stack_id']}",
        params={"endpointId": endpoint},
        json={
            "stackFileContent": reverse,
            "env": [],
            "prune": True,
            "pullImage": False,
        },
    )
    rep.raise_for_status()
    base["selected"] = fixture.OLD_IMAGE
    await fixture.wait_native_stack(adapter, ref, base)
    assert (await version("selected")).startswith(before)
    assert (await version("held")).startswith(before), (
        "expected the cached tag to move the unselected service"
    )
    print(
        "Partial Stack PUT with pullImage=false and local alias moved: unselected service now runs",
        await version("held"),
        flush=True,
    )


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
            # Keep the unselected service immutable across the Stack-wide pull.
            pinned = (
                await fixture.podman(
                    "exec",
                    owned.engine_name,
                    "docker",
                    "image",
                    "inspect",
                    "--format",
                    "{{index .RepoDigests 0}}",
                    fixture.NEW_IMAGE,
                )
            ).stdout.strip()
            assert "@sha256:" in pinned
            images = {"api": fixture.OLD_IMAGE, "worker": pinned}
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
                if os.getenv("RT_STACK_PARTIAL_PROBE") == "1":
                    await partial_pull(owned, api, adapter, endpoint)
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
