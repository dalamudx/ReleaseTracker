"""Exercise Go Stack update and immutable recovery only inside the temporary Portainer/DinD fixture."""

import asyncio
import base64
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
from releasetracker.services.deployment_diff import observed_state, protected_state
from releasetracker.services.recovery_diff import build_review, project
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from dataclasses import asdict
from types import SimpleNamespace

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


async def scoped_compose(owned, adapter, endpoint):
    """Positive control in an independent, fixture-owned CLI project, never the Portainer data directory."""

    async def docker(*args):
        return (
            await fixture.podman(
                "exec", owned.engine_name, "docker", *args, timeout=180
            )
        ).stdout.strip()

    alias = "127.0.0.1:5000/test/held:1.0"
    project = "rt-scoped-control"
    ref = {"endpoint_id": endpoint, "stack_name": project}
    args = ["compose", "-p", project, "-f", "/rt-scoped.yml"]
    raw = "services:\n" + "".join(
        f'  {s}:\n    image: {alias}\n    command: ["sleep", "infinity"]\n'
        for s in ("held", "selected")
    )
    # The one fixed file is private to the disposable DinD container. Nothing is mounted from a business host.
    await fixture.podman(
        "exec",
        owned.engine_name,
        "sh",
        "-c",
        'printf %s "$1" | base64 -d > /rt-scoped.yml',
        "fixture",
        base64.b64encode(raw.encode()).decode(),
    )
    await docker("tag", fixture.OLD_IMAGE, alias)
    await docker(*args, "up", "-d", "--pull", "never")
    images = {"held": alias, "selected": alias}
    await fixture.wait_native_stack(adapter, ref, images)
    held = await service_identity(adapter, ref, "held")
    selected = await service_identity(adapter, ref, "selected")
    assert held[1] == selected[1]
    # Remote alias already refers to 3.21, pull changes the shared local alias too. Only selected may be recreated.
    await docker(*args, "pull", "selected")
    await docker(
        *args, "up", "-d", "--no-deps", "--no-build", "--force-recreate", "selected"
    )
    await fixture.wait_native_stack(adapter, ref, images)
    new = await service_identity(adapter, ref, "selected")
    assert new[0] != selected[0] and new[1] != selected[1]
    assert (await docker("exec", new[0], "cat", "/etc/alpine-release")).startswith(
        "3.21."
    )
    assert held == await service_identity(adapter, ref, "held")
    assert (await docker("exec", held[0], "cat", "/etc/alpine-release")).startswith(
        "3.20."
    )
    selected_image = await docker("image", "inspect", "--format", "{{.Id}}", alias)
    with tempfile.TemporaryDirectory(prefix="pi-task.", dir="/data/temp") as sub:
        evidence = Path(sub, "replicas.json")
        # Keep only immutable identity data from these two disposable Alpine images.
        records = {}
        for image_id in (held[1], new[1]):
            obj = json.loads(await docker("image", "inspect", image_id))[0]
            records[image_id] = [{k: obj[k] for k in ("Id", "RepoTags", "RepoDigests")}]
        digest = next(
            r.split("@", 1)[1]
            for r in records[new[1]][0]["RepoDigests"]
            if r.startswith(alias.rsplit(":", 1)[0] + "@")
        )
        evidence.write_text(
            json.dumps(
                {
                    "project": project,
                    "image": selected_image,
                    "records": records,
                    "alias": alias,
                    "digest": digest,
                    "held": json.loads(await docker("inspect", held[0])),
                    "selected": json.loads(await docker("inspect", new[0])),
                }
            )
        )
        proc = await asyncio.create_subprocess_exec(
            "go",
            "test",
            "-mod=readonly",
            "./internal/adapter/sshruntime",
            "-run",
            "^TestOwnedEngineReplicas$",
            "-count=1",
            "-v",
            cwd=ROOT / "backend-go",
            env={**os.environ, "RT_NATIVE_REPLICAS": str(evidence)},
        )
        assert await proc.wait() == 0
        if os.environ.get("RT_SSH_RECONCILE_DRIFT") == "1":
            # Simulate an operator deliberately selecting an independent third image on the owned project.
            stopped = await docker("create", fixture.NEW_IMAGE)
            third = await docker(
                "commit",
                "--change",
                "LABEL org.release-tracker.fixture=manual-reconcile",
                stopped,
            )
            await docker("rm", stopped)
            await docker("tag", third, alias)
            await docker(
                *args,
                "up",
                "-d",
                "--pull",
                "never",
                "--no-build",
                "--no-deps",
                "--force-recreate",
                "selected",
            )
            actual = await service_identity(adapter, ref, "selected")
            local = await docker("image", "inspect", "--format", "{{.Id}}", alias)
            assert actual[1] == local and len({held[1], new[1], local}) == 3
            assert await service_identity(adapter, ref, "held") == held
            record = Path(sub, "reconcile.json")
            obj = json.loads(await docker("inspect", actual[0]))[0]
            record.write_text(
                json.dumps(
                    {
                        "project": project,
                        "listings": {
                            label: await docker(
                                "ps",
                                "--all",
                                "--no-trunc",
                                "--filter",
                                f"label={label}={project}",
                                "--filter",
                                "label=com.docker.compose.service=selected",
                                "--format",
                                "{{.ID}}",
                            )
                            for label in (
                                "com.docker.compose.project",
                                "io.podman.compose.project",
                            )
                        },
                        "compose": raw,
                        "historical": held[1],
                        "checked": new[1],
                        "local": local,
                        "alias": alias,
                        "container": {k: obj[k] for k in ("Id", "Image", "State")},
                    }
                )
            )
            proc = await asyncio.create_subprocess_exec(
                "bash",
                "backend-go/compat/run-oracle.sh",
                "ssh-recovery",
                cwd=ROOT,
                env={
                    **os.environ,
                    "RT_SSH_RECONCILE_RECORD": str(record),
                    "PATH": os.pathsep.join(
                        p
                        for p in os.environ["PATH"].split(os.pathsep)
                        if p != os.environ["RT_GRAPH"]
                    ),
                },
            )
            assert await proc.wait() == 0
    saved = await fixture.podman("exec", owned.engine_name, "cat", "/rt-scoped.yml")
    assert saved.stdout == raw
    print(
        "Scoped CLI only: selected 3.21, held 3.20; shared mutable alias, identical held ID, image ID, start time and project file",
        flush=True,
    )


async def service_identity(adapter, ref, service):
    groups = await portainer_recovery.containers(adapter, ref)
    (container,) = groups[service]
    identity = (container["id"], container["image_id"], container["state"]["StartedAt"])
    assert all(identity)
    return identity


async def check_stack_batch(owned, api, adapter, ref, compose, moved):
    """Send the same tag-only Stack edit on fresh engines, varying only worker's local tag."""
    async def docker(*args):
        return (await fixture.podman('exec', owned.engine_name, 'docker', *args)).stdout.strip()

    old, new = fixture.OLD_IMAGE, fixture.NEW_IMAGE
    by_service = {s: await service_identity(adapter, ref, s) for s in ('api', 'worker')}
    initial = by_service['worker']
    assert by_service['api'][1] == initial[1]
    if moved:
        await docker('tag', new, old)
    local = await docker('image', 'inspect', '--format', '{{.Id}}', old)
    target = await docker('image', 'inspect', '--format', '{{.Id}}', new)
    assert target != initial[1] and local == (target if moved else initial[1])
    assert await service_identity(adapter, ref, 'worker') == initial  # Retag alone never restarts a container.
    stanza = f'  api:\n    image: {old}\n'
    assert compose.count(stanza) == 1
    updated = compose.replace(stanza, f'  api:\n    image: {new}\n')
    res = await api.put(f"/api/stacks/{ref['stack_id']}", params={'endpointId': ref['endpoint_id']},
                        json={'stackFileContent': updated, 'env': [], 'prune': False, 'repullImageAndRedeploy': False})
    res.raise_for_status()
    await fixture.wait_native_stack(adapter, ref, {'api': new, 'worker': old})
    assert await adapter.fetch_stack_file(endpoint_id=ref['endpoint_id'], stack_id=ref['stack_id']) == updated
    selected = await service_identity(adapter, ref, 'api')
    after = await service_identity(adapter, ref, 'worker')
    print(f'local_tag_moved={moved} http={res.status_code} local={local} api={by_service["api"]} -> {selected} '
          f'worker={initial} -> {after}', flush=True)
    for observed in (selected, after):
        native = json.loads(await docker('container', 'inspect', observed[0]))[0]
        assert native['State']['Running'] and (native['Id'], native['Image'], native['State']['StartedAt']) == observed
    assert selected[0] != by_service['api'][0] and selected[1] == target
    assert after[1] == local and (after[0] != initial[0]) == moved and (after[2] != initial[2]) == moved

async def no_repull_scope(owned, api, adapter, ref, compose, pinned):
    """Measure two non-forced Stack PUTs on a disposable endpoint."""
    async def docker(*args):
        return (await fixture.podman("exec", owned.engine_name, "docker", *args)).stdout.strip()

    old = fixture.OLD_IMAGE
    old_pin = await docker("image", "inspect", "--format", "{{index .RepoDigests 0}}", old)
    assert "@sha256:" in old_pin and old_pin != pinned
    original = await service_identity(adapter, ref, "worker")
    api_before = await service_identity(adapter, ref, "api")
    assert original[1] == api_before[1]
    # A native container is an independent oracle for the platform image behind the index digest.
    control = await docker("create", "--pull=never", pinned, "true")
    try:
        approved = await docker("inspect", "--format", "{{.Image}}", control)
    finally:
        await docker("rm", control)
    assert approved != original[1]
    # Positive API control: both services declare the same tag; recreate only the bound container.
    saved = "rt-owned-no-repull:before"
    await docker("tag", old, saved)
    for image, expect_old in [(fixture.NEW_IMAGE, False), (saved, True)]:
        if expect_old:
            # Move the alias after the last read of the approved image, before the second recreate.
            current = await docker("image", "inspect", "--format", "{{json .RepoDigests}}", old)
            assert pinned in json.loads(current)
        await docker("tag", image, old)
        res = await api.post(f"/api/docker/{ref['endpoint_id']}/containers/{api_before[0]}/recreate",
                             json={"PullImage": False})
        res.raise_for_status()
        expected_id = res.json()["Id"]
        await fixture.wait_native_stack(adapter, ref, {"api": old, "worker": old})
        selected = await service_identity(adapter, ref, "api")
        assert selected[0] == expected_id and selected[0] != api_before[0]
        assert selected[1] == (original[1] if expect_old else approved)
        assert await service_identity(adapter, ref, "worker") == original
        assert await adapter.fetch_stack_file(endpoint_id=ref["endpoint_id"], stack_id=ref["stack_id"]) == compose
        api_before = selected
    print("Container recreate API: shared tag forward and back, only selected changed; Stack file unchanged", flush=True)
    print("Recreate: stable alias ran approved digest; after alias moved, the same request ran the other image", flush=True)
    # Stage an independent candidate using only the Portainer API while the shared alias is back at old.
    engine = f"/api/endpoints/{ref['endpoint_id']}/docker/containers"
    res = await api.post(f"{engine}/create", json={"Image": pinned, "Cmd": ["sleep", "infinity"]})
    res.raise_for_status()
    candidate = res.json()["Id"]
    try:
        (await api.post(f"{engine}/{candidate}/start")).raise_for_status()
        assert await docker("inspect", "--format", "{{.State.Running}} {{.Image}}", candidate) == "true " + approved
        assert await service_identity(adapter, ref, "worker") == original
        assert await service_identity(adapter, ref, "api") == api_before
        assert await adapter.fetch_stack_file(endpoint_id=ref["endpoint_id"], stack_id=ref["stack_id"]) == compose
    finally:
        (await api.delete(f"{engine}/{candidate}", params={"force": "1", "v": "1"})).raise_for_status()
    print("Portainer Engine API: separate candidate ran approved digest with moved alias; both services unchanged", flush=True)
    if os.getenv('RT_STACK_CE_2454_PROBE') == '1':
        # On this disposable two-service Stack, change only the runtime tag; never edit the stored declaration.
        old_id = api_before[0]
        spec = json.loads(await docker('inspect', old_id))[0]
        peer = json.loads(await docker('inspect', original[0]))[0]
        name = spec['Name'].lstrip('/')
        config = {**spec['Config'], 'Image': fixture.NEW_IMAGE,
                  'Labels': {**spec['Config']['Labels'], 'com.docker.compose.image': approved}}
        assert not spec['Mounts'] and not spec['HostConfig']['PortBindings']
        networks = {net: {'Aliases': opts['Aliases']} for net, opts in spec['NetworkSettings']['Networks'].items()}
        result = await api.post(f'{engine}/create', params={'name': 'rt-tag-control'}, json={**config,
            'HostConfig': spec['HostConfig'], 'NetworkingConfig': {'EndpointsConfig': networks}})
        result.raise_for_status()
        new_id = result.json()['Id']
        assert new_id != old_id
        (await api.post(f'{engine}/{old_id}/stop')).raise_for_status()
        (await api.delete(f'{engine}/{old_id}')).raise_for_status()
        (await api.post(f'{engine}/{new_id}/rename', params={'name': name})).raise_for_status()
        (await api.post(f'{engine}/{new_id}/start')).raise_for_status()
        await fixture.wait_native_stack(adapter, ref, {'api': fixture.NEW_IMAGE, 'worker': old},
                                        {'api': approved, 'worker': original[1]})
        assert json.loads(await docker('inspect', original[0]))[0] == peer
        saved_file = await adapter.fetch_stack_file(endpoint_id=ref['endpoint_id'], stack_id=ref['stack_id'])
        assert saved_file == compose
        result = await api.put(f"/api/stacks/{ref['stack_id']}", params={'endpointId': ref['endpoint_id']},
            json={'stackFileContent': saved_file, 'env': [], 'prune': False, 'repullImageAndRedeploy': False})
        result.raise_for_status()
        await fixture.wait_native_stack(adapter, ref, {'api': old, 'worker': old},
                                        {'api': original[1], 'worker': original[1]})
        api_before = await service_identity(adapter, ref, 'api')
        assert api_before[0] not in (old_id, new_id) and json.loads(await docker('inspect', original[0]))[0] == peer
        print('Runtime tag control: bound B ran new tag; ordinary redeploy of saved file reverted B, peer unchanged', flush=True)
    for moved, previous, target in [(False, old, pinned), (True, pinned, old_pin)]:
        if moved:
            await docker("tag", fixture.NEW_IMAGE, old)
        before = await service_identity(adapter, ref, "worker")
        assert before[1] == original[1]
        stanza = f"  api:\n    image: {previous}\n"
        assert compose.count(stanza) == 1
        compose = compose.replace(stanza, f"  api:\n    image: {target}\n")
        res = await api.put(
            f"/api/stacks/{ref['stack_id']}", params={"endpointId": ref["endpoint_id"]},
            json={"stackFileContent": compose, "env": [], "prune": False, "repullImageAndRedeploy": False},
        )
        res.raise_for_status()
        async with asyncio.timeout(60):
            while True:
                status = await api.get(f"/api/stacks/{ref['stack_id']}")
                status.raise_for_status()
                if status.json()["Status"] == 1:  # Portainer StackStatusActive
                    break
                await asyncio.sleep(0.5)
        await fixture.wait_native_stack(adapter, ref, {"api": target, "worker": old})
        assert await adapter.fetch_stack_file(endpoint_id=ref["endpoint_id"], stack_id=ref["stack_id"]) == compose
        selected = await service_identity(adapter, ref, "api")
        held = await service_identity(adapter, ref, "worker")
        assert selected[0] != api_before[0] and selected[1] != api_before[1]
        assert (selected[1] == original[1]) == moved
        print(f"no-repull moved_alias={moved}: selected_image_changed=True; peer unchanged "
              f"id={held[0] == before[0]} image={held[1] == before[1]} start={held[2] == before[2]}", flush=True)
        if moved:
            assert held[1] == api_before[1] and all(a != b for a, b in zip(held, before, strict=True))
        else:
            assert held == before
        api_before = selected


async def check_queued_review(work, adapter):
    keys = SystemKeyManager(work / "system-secrets.json")
    await keys.initialize()
    store = SQLiteStorage(str(work / "releases.db"), keys)
    try:
        await store.initialize()
        db = await store._get_connection()
        async with db.execute("SELECT payload FROM tasks WHERE kind='recover' AND state='queued'") as cursor:
            (row,) = await cursor.fetchall()
        task = json.loads(row[0])
        executor = await store.get_executor_config(task["executor_id"])
        snapshot = await store.get_executor_snapshot_by_id(executor.id, task["snapshot_id"])
        review = await build_review(store, executor, adapter, snapshot)
        assert review["scope"] == "stack_configuration" and review["lines"]
        assert review["review_fingerprint"] == task["review_fingerprint"], "Stack confirmation differs"
    finally:
        await store.close()

async def run(work):
    # Use the same manifest digest through the mirror already used by the nested engine.
    docker = "docker.m.daocloud.io/library/docker@" + fixture.DIND_IMAGE.split("@")[1]
    # Keep a slow public registry pull outside the fixture's shorter daemon-start timeout.
    await fixture.podman("pull", docker, timeout=300)
    with patch.object(fixture, "DIND_IMAGE", docker):
        replica_probe = os.getenv("RT_STACK_REPLICA_PROBE") == "1"
        multi_probe = os.getenv('RT_STACK_MULTI_REPLICA_PROBE') == '1'
        batch = os.getenv('RT_STACK_BATCH_PROBE', '')
        assert batch in ('', 'stable', 'moved')
        scoped_2454 = bool(batch) or replica_probe or multi_probe or os.getenv("RT_STACK_CE_2454_PROBE") == "1"
        ce_2454 = scoped_2454 or os.getenv('RT_STACK_FULL_CE_2454') == '1'
        version = "2.45.4" if ce_2454 else "2.45.1"
        image = ("docker.m.daocloud.io/portainer/portainer-ce@sha256:18616fff2998f8ca0e8ebe7f028658ae1682859cf43f212f81a849c1093ad639"
                 if ce_2454 else fixture.PORTAINER_IMAGE)
        async with fixture.isolated_portainer(image=image, version=version) as owned:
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
            no_repull = scoped_2454 or os.getenv("RT_STACK_NO_REPULL_PROBE") == "1"
            images = {"api": fixture.OLD_IMAGE, "worker": fixture.OLD_IMAGE if no_repull else pinned}
            compose = "services:\n" + "".join(
                f'  {name}:\n    image: {image}\n    command: ["sleep", "infinity"]\n    stop_grace_period: 1s\n'
                for name, image in images.items()
            )
            if multi_probe:
                compose = compose.replace('  api:\n', '  api:\n    deploy:\n      replicas: 2\n', 1)
            if replica_probe:
                from replica_probe import fixture_compose
                compose = fixture_compose(fixture.OLD_IMAGE)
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
                if multi_probe:
                    from multi_replica_probe import verify_replacements
                    await verify_replacements(work, owned, api, adapter, ref, key, compose, pinned)
                    return
                await fixture.wait_native_stack(adapter, ref, images)
                if replica_probe:
                    from replica_probe import replace_and_restore
                    (work / 'fixture.json').write_text(json.dumps(dict(Base=owned.base_url, Key=key, Endpoint=endpoint,
                        Stack=stack, Digest=pinned.split('@')[1], ReplicaTag=fixture.OLD_IMAGE.rsplit(':', 1)[1])))
                    (work / 'fixture.json').chmod(0o600)
                    await replace_and_restore(work, owned, api, adapter, ref, compose, pinned)
                    return
                if batch:
                    await check_stack_batch(owned, api, adapter, ref, compose, batch == 'moved')
                    return
                if no_repull:
                    await no_repull_scope(owned, api, adapter, ref, compose, pinned)
                    return
                expected = await portainer_recovery.capture(adapter, ref, compose)
                await portainer_recovery.preflight(adapter, ref, expected)
                snapshot = await adapter.capture_snapshot(ref, "")
                observed, _ = project(snapshot)
                overrides = {}
                state = await observed_state(adapter, ref, snapshot, observed, configuration_projection=overrides)
                signer = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret="fixture-only"))
                native_hash = protected_state(signer, state['native_configuration'])
                override_hash = protected_state(signer, overrides)
                (work / "fixture.json").write_text(
                    json.dumps(
                        dict(
                            base=owned.base_url,
                            key=key,
                            endpoint=endpoint,
                            stack=stack,
                            expected=expected,
                            targets=[asdict(target) for target in await adapter.discover_targets()],
                            native_hash=native_hash, override_hash=override_hash,
                            digest=pinned.split("@", 1)[1],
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
                captured = json.loads((work / "go-stack-snapshot.json").read_bytes())
                assert captured == snapshot, "native Stack recovery snapshot differs"
                await adapter.validate_snapshot(ref, captured)
                peer = await service_identity(adapter, ref, "worker")
                proc = await asyncio.create_subprocess_exec(
                    "go", "test", "-mod=readonly", "./repository/sqlite", "-run",
                    "^TestOwnedPortainerQueueApproval$", "-v", "-count=1",
                    cwd=ROOT / "backend-go", env={**os.environ, "RT_PORTAINER_DIR": str(work)},
                )
                assert await proc.wait() == 0
                assert await service_identity(adapter, ref, "worker") == peer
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
                    # Direct Portainer control, not the Go adapter: one selected image, one immutable peer.
                    before = await service_identity(adapter, ref, "worker")
                    result = await adapter.update_stack_services(ref, {"api": pinned})
                    assert result.updated_services == ["api"]
                    await fixture.wait_native_stack(
                        adapter, ref, {"api": pinned, "worker": pinned}
                    )
                    after = await service_identity(adapter, ref, "worker")
                    assert (
                        before[1] == after[1]
                        and before[0] != after[0]
                        and before[2] != after[2]
                    )
                    print(
                        "Unscoped PUT recreated digest-pinned peer: same image, different container ID and start time",
                        flush=True,
                    )
                    await partial_pull(owned, api, adapter, endpoint)
                    await scoped_compose(owned, adapter, endpoint)
                else:
                    from releasetracker.services.deployment_readiness_probes import _portainer_containers
                    before = await _portainer_containers(adapter, ref)
                    proc = await asyncio.create_subprocess_exec(
                        "go", "test", "-mod=readonly", "./repository/sqlite", "-run",
                        "^TestOwnedPortainerQueueSubmit$", "-count=1", "-v", cwd=ROOT / "backend-go",
                        env={**os.environ, "RT_PORTAINER_DIR": str(work)},
                    )
                    assert await proc.wait() == 0
                    assert json.loads((work / "stack-baseline.json").read_bytes()) == {"kind": "portainer_stack", "containers": before}
                    await fixture.wait_native_stack(adapter, ref, dict.fromkeys(images, pinned),
                                                    dict.fromkeys(images, expected["services"]["worker"]["image_id"]))
                    owner = json.loads((work / "stack-owner.json").read_bytes())
                    after = await _portainer_containers(adapter, ref)
                    assert set(after) == set(images)
                    assert all(rows and all(row["markers"] == owner for row in rows) for rows in after.values())
                    await check_queued_review(work, adapter)
                    proc = await asyncio.create_subprocess_exec(
                        "go", "test", "-mod=readonly", "./repository/sqlite", "-run",
                        "^TestOwnedPortainerQueueRestore$", "-count=1", "-v", cwd=ROOT / "backend-go",
                        env={**os.environ, "RT_PORTAINER_DIR": str(work)},
                    )
                    assert await proc.wait() == 0
                    await fixture.wait_native_stack(adapter, ref, images,
                                                    {s: e["image_id"] for s, e in expected["services"].items()})
                    assert await adapter.fetch_stack_file(endpoint_id=endpoint, stack_id=stack) == compose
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
