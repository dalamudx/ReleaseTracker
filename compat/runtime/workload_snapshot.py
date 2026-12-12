"""Record released executor models, configuration identities and bound images on synthetic data only."""

import asyncio
import json
import os
from releasetracker.config import ExecutorConfig, RuntimeConnectionConfig
from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_targets import resolve_deployment_targets
from releasetracker.services.deployment_readiness import snapshot_readiness_profile
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    assert database_path().is_file()
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        if os.environ.get("RT_SSH_QUEUE_ORACLE") == "1":
            # Use an explicit channel so the release collects per-service native artifact evidence.
            from releasetracker.storage import sqlite_selection as selection

            db = await store._get_connection()
            await db.execute(
                "UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json(?)) WHERE id=10",
                (
                    json.dumps(
                        [
                            dict(
                                release_channel_key="stable",
                                name="stable",
                                type="release",
                            )
                        ]
                    ),
                ),
            )
            await db.commit()
            await selection.refresh_selections(
                store, await store.get_aggregate_tracker("edge")
            )
        d = DeployTasks(store, None)
        credential = await store.create_credential(
            Credential(
                name="workload",
                type="kubernetes_runtime",
                secrets={"kubeconfig": "fixture only; no remote client is opened"},
            )
        )
        cases = []
        for i, kind in enumerate(("Deployment", "StatefulSet", "DaemonSet")):
            cfg = (
                {"in_cluster": True, "namespace": "fixture"}
                if i == 0
                else {"context": "fixture", "namespaces": ["one", "fixture"]}
            )
            conn = await store.create_runtime_connection(
                RuntimeConnectionConfig(
                    name="kube-" + kind,
                    type="kubernetes",
                    config=cfg,
                    credential_id=credential if i else None,
                )
            )
            ex = ExecutorConfig(
                name="workload-" + kind,
                runtime_connection_id=conn,
                runtime_type="kubernetes",
                tracker_name="edge",
                update_mode="immediate",
                target_ref={
                    "mode": "kubernetes_workload",
                    "namespace": "fixture",
                    "kind": kind,
                    "name": "fixture",
                    "services": [
                        {"service": " web ", "image": "nginx:1.0"},
                        {"service": "WEB", "image": "duplicate"},
                        {"service": "proxy", "image": "haproxy:1.0"},
                    ],
                    "service_count": 2,
                },
                service_bindings=[
                    {
                        "service": "web",
                        "tracker_source_id": 10,
                        "channel_name": "stable",
                    },
                    {
                        "service": "proxy",
                        "tracker_source_id": 10,
                        "channel_name": "stable",
                    },
                ],
            )
            eid = await store.create_executor_config(ex)
            ex = await store.get_executor_config(eid)
            resolved = await resolve_deployment_targets(store, ex, manual=True)
            if i == 0:
                await managed_pull_policy(store, ex, resolved)
            cases.append(
                dict(
                    id=eid,
                    config=ex.model_dump(mode="json", exclude={"health_check"}),
                    identity=await d.identity(ex),
                    health=await snapshot_readiness_profile(store, ex),
                    resolved=resolved,
                )
            )
        key = await store.create_credential(
            Credential(
                name="stack",
                type="portainer_runtime",
                secrets={"api_key": "fixture only"},
            )
        )
        conn = await store.create_runtime_connection(
            RuntimeConnectionConfig(
                name="stack",
                type="portainer",
                config={"base_url": "https://fixture.invalid", "endpoint_id": 7},
                credential_id=key,
            )
        )
        for n, optional in enumerate(
            ({}, {"entrypoint": "compose.yml", "project_path": "/data/compose/19"})
        ):
            ex = ExecutorConfig(
                name=f"stack-{n}",
                runtime_connection_id=conn,
                runtime_type="portainer",
                tracker_name="edge",
                update_mode="immediate",
                target_ref={
                    "mode": "portainer_stack",
                    "endpoint_id": 7,
                    "stack_id": 19 + n,
                    "stack_type": "standalone",
                    "stack_name": f"fixture-{n}",
                    **optional,
                },
                service_bindings=[
                    {"service": s, "tracker_source_id": 10, "channel_name": "stable"}
                    for s in ("web", "proxy")
                ],
            )
            eid = await store.create_executor_config(ex)
            ex = await store.get_executor_config(eid)
            cases.append(
                dict(
                    id=eid,
                    config=ex.model_dump(mode="json", exclude={"health_check"}),
                    identity=await d.identity(ex),
                    health=await snapshot_readiness_profile(store, ex),
                    resolved=await resolve_deployment_targets(store, ex, manual=True),
                )
            )
            receipt = await d.enqueue(eid, manual=True)
            cases[-1]["task"] = receipt["task_id"]
        for case in cases:
            case["run_task"] = (await d.enqueue(case["id"], manual=True))["task_id"]
        # The release queue consumes a persisted verified reservation; SSH I/O is separately tested with the pinned loopback pair.
        import asyncssh
        from releasetracker.services.ssh_compose_ownership import _key

        pin = (
            asyncssh.generate_private_key("ssh-ed25519")
            .export_public_key()
            .decode()
            .strip()
        )
        port = 22
        if os.environ.get("RT_SSH_QUEUE_ORACLE") == "1":
            peer = json.loads(database_path().with_name("ssh-peer.json").read_text())
            pin = peer["pin"]
            port = peer["port"]
            assert type(port) is int and 0 < port <= 65535
        sshkey = await store.create_credential(
            Credential(
                name="ssh-owned",
                type="ssh",
                secrets={"auth_method": "password", "password": "target-only"},
            )
        )
        sshconn = await store.create_runtime_connection(
            RuntimeConnectionConfig(
                name="ssh-owned",
                type="ssh",
                credential_id=sshkey,
                config={
                    "host": "127.0.0.1",
                    "username": "fixture",
                    "host_key": pin,
                    "port": port,
                },
            )
        )
        queue_rows = []
        for n, strategy in enumerate(("source", "override")):
            name = f"rt-owned-{n}"
            ref = {
                "mode": "ssh_compose",
                "project": name,
                "working_dir": "/owned",
                "config_files": ["compose.yml"],
                "tool": "docker_compose",
                "write_strategy": strategy,
            }
            ex = ExecutorConfig(
                name=name,
                runtime_connection_id=sshconn,
                image_selection_mode="use_tracker_image_and_tag"
                if n
                else "replace_tag_on_current_image",
                image_reference_mode="tag" if n else "digest",
                runtime_type="ssh",
                tracker_name="edge",
                update_mode="immediate",
                target_ref=ref,
                service_bindings=[
                    {"service": s, "tracker_source_id": 10, "channel_name": "stable"}
                    for s in ("web", "proxy")
                ],
            )
            ex._ssh_ownership = {
                "runtime_key": _key(["docker", "isolated-daemon"]),
                "project": name,
                "working_dir": "/owned",
            }
            eid = await store.create_executor_config(ex)
            ex = await store.get_executor_config(eid)
            receipt = await d.enqueue(eid, manual=True)
            from releasetracker.executor_scheduler_target_resolution import (
                _build_target_image_value,
            )

            current = {
                "web": "registry.test:5443/team/web:v0",
                "proxy": "edge.test/proxy@sha256:" + "0" * 64,
                "unbound": "edge.test/proxy:peer",
            }
            images = {}
            source = await store.get_tracker_source(10)
            resolved = await resolve_deployment_targets(store, ex, manual=True)
            for b, v in zip(ex.service_bindings, resolved, strict=True):
                images[b.service] = _build_target_image_value(
                    current_image=current[b.service],
                    target_version=v["target"][0],
                    target_digest=v["target"][1],
                    executor_config=ex,
                    tracker_source=source,
                    tracker_source_type="container",
                )
            admission = (
                await ssh_admission(store, ex, receipt["task_id"], images, peer)
                if os.environ.get("RT_SSH_QUEUE_ORACLE") == "1"
                else None
            )
            queue_rows.append(
                dict(
                    executor=eid,
                    task=receipt["task_id"],
                    identity=await d.identity(ex),
                    current=current,
                    images=images,
                    admission=admission,
                )
            )
        if os.environ.get("RT_SSH_QUEUE_ORACLE") == "1":
            import hashlib
            from releasetracker.services.recovery_tasks import RecoveryTasks
            from releasetracker.services.ssh_compose_plan import (
                SSHComposeTarget,
                fingerprint,
            )
            from releasetracker.services.ssh_compose_snapshot import save_snapshot

            target = SSHComposeTarget(
                project="reconcile",
                working_dir="/reconcile",
                config_files=["compose.yml"],
                tool="docker_compose",
                write_strategy="override",
            )
            ref = target.model_dump(mode="json")
            e = ExecutorConfig(
                name="reconcile",
                runtime_connection_id=sshconn,
                runtime_type="ssh",
                tracker_name="edge",
                update_mode="immediate",
                target_ref=ref,
                service_bindings=[
                    {
                        "service": "web",
                        "tracker_source_id": 10,
                        "channel_name": "stable",
                    }
                ],
            )
            e._ssh_ownership = {
                "runtime_key": _key(["docker", "isolated-daemon"]),
                "project": "reconcile",
                "working_dir": "/reconcile",
            }
            eid = await store.create_executor_config(e)
            e = await store.get_executor_config(eid)
            conn = await store.get_runtime_connection(sshconn)
            lock = (
                "/reconcile/.releasetracker-"
                + hashlib.sha256(b"/reconcile\0reconcile").hexdigest()[:20]
                + ".lock"
            )
            src = target.path("compose.yml")
            override = target.override_file
            payload = dict(
                target=ref,
                connection_id=sshconn,
                connection_identity={
                    k: conn.config.get(k)
                    for k in (
                        "host",
                        "port",
                        "username",
                        "host_key",
                        "proxy_connection_id",
                    )
                },
                lock_path=lock,
                lock_token="c" * 32,
                inputs={
                    src: fingerprint('services: {web: {image: "nginx:1"}}\n'),
                    target.path(".env"): None,
                    override: None,
                },
                changes=[
                    dict(
                        path=override,
                        before=None,
                        after_sha256=fingerprint(
                            'services: {web: {image: "nginx:2"}}\n'
                        ),
                    )
                ],
                previous_images={"web": "nginx:1"},
            )
            sid = await save_snapshot(store, eid, None, payload)
            recovery = RecoveryTasks(store, None)
            tasks = {
                action: (await recovery.enqueue_recovery(e, sid, action))["task_id"]
                for action in ("restore_files", "verify_and_unlock")
            }
            database_path().with_name("ssh-recover-tasks.json").write_text(
                json.dumps(dict(snapshot=sid, tasks=tasks))
            )
        database_path().with_name("ssh-queue.json").write_text(json.dumps(queue_rows))
        (database_path().parent / "workload-snapshot.json").write_text(
            json.dumps(cases)
        )
        print(
            "3 Kubernetes and 2 Portainer executor configurations: normalized targets, bindings and configuration fingerprints"
        )
    finally:
        await store.close()


async def ssh_admission(store, ex, tid, images, peer):
    from contextlib import asynccontextmanager
    from types import SimpleNamespace
    from unittest.mock import patch
    from releasetracker.services import ssh_compose_deploy as runtime
    from releasetracker.services.deployment_plan import plan_fingerprint
    from releasetracker.services import ssh_transport
    from releasetracker.services.ssh_compose_plan import SSHComposeTarget

    target = SSHComposeTarget(**ex.target_ref)
    rendered = peer["renders"][target.project]

    async def resolve(_):
        return None, target, images

    @asynccontextmanager
    async def cm(*_):
        yield SimpleNamespace(sftp=cm)

    async def state(*_):
        return (
            {"/owned/compose.yml": peer["doc"]},
            {},
            rendered,
            {"RT_LABEL": "private-render-value"},
            None,
        )

    async def running(*_):
        return {"web": ["sha256:" + "a" * 64], "proxy": ["sha256:" + "b" * 64]}

    async def inspect(_, __, ref):
        repo = {
            "sha256:" + "a" * 64: "registry.test:5443/team/web",
            "sha256:" + "b" * 64: "edge.test/proxy",
        }[ref]
        return {
            "Id": ref,
            "RepoTags": [repo + ":1.0"],
            "RepoDigests": [repo + "@sha256:" + "1" * 64],
        }

    task = await store.tasks.get(tid)
    with (
        patch.object(ssh_transport, "open_ssh_session", cm),
        patch.object(runtime, "open_ssh_session", cm),
        patch.object(runtime, "read_state", state),
        patch.object(runtime, "running_image_ids", running),
        patch.object(runtime, "inspect_image", inspect),
    ):
        service = DeployTasks(store, SimpleNamespace(_resolve_ssh_update=resolve))
        e = await service._collect_admission_evidence(ex, task)
        plan, _ = await runtime.make_plan(None, None, target, images)
    # Schedule just this fixture task ahead of unrelated synthetic queue entries. The claim and approval are made by the release itself.
    from releasetracker.storage.sqlite_deployment_admission import (
        DeploymentAdmissionStore,
    )

    db = await store._get_connection()
    await db.execute("UPDATE tasks SET due_at=-1 WHERE id=?", (tid,))
    await db.commit()
    claim = await store.tasks.claim("deploy")
    assert claim and claim["id"] == tid
    assert e.version_evidence and {p["service"] for p in e.version_evidence} == set(
        images
    )
    manager = DeploymentAdmissionStore(store)
    pending = await manager.stage(claim, e)
    assert pending["state"] == "pending", pending["reason"]
    approved = await manager.approve(
        tid, pending["id"], pending["fingerprint"], "isolated-admin"
    )
    assert approved["state"] == "approved"
    from releasetracker.services.ssh_compose_plan import fingerprint
    import hashlib

    conn = await store.get_runtime_connection(ex.runtime_connection_id)
    point = dict(
        target=target.model_dump(),
        connection_id=conn.id,
        host_key=conn.config["host_key"],
        connection_identity={
            k: conn.config.get(k)
            for k in ("host", "port", "username", "host_key", "proxy_connection_id")
        },
        lock_path="/owned/.releasetracker-"
        + hashlib.sha256(("/owned\0" + target.project).encode()).hexdigest()[:20]
        + ".lock",
        lock_token="a" * 32,
        changes=[
            dict(path=c.path, before=c.before, after_sha256=fingerprint(c.after))
            for c in plan.changes
        ],
        inputs={k: fingerprint(v) for k, v in plan.files.items()},
        previous_images=e.configuration["current_services"],
        managed_markers={},
        plan_id=plan.public_summary()["plan_id"],
    )
    return dict(
        plan=approved["id"],
        point=point,
        runtime=e.runtime_identity,
        target=e.target_identity,
        identity=e.identity_key,
        hash=e.evidence_hash,
        fingerprint=plan_fingerprint(task, e),
        proofs=e.version_evidence,
        diff=e.configuration_diff,
        current_hash=e.configuration_hash,
        desired_hash=e.desired_configuration_hash,
    )


async def managed_pull_policy(store, ex, resolved):
    """Synthetic controller evidence through released approval storage; never run an adapter."""
    from dataclasses import replace
    from releasetracker.services.deployment_plan import TargetEvidence, managed_markers
    from releasetracker.services.deployment_diff import configuration_state
    from releasetracker.storage.sqlite_deployment_admission import (
        DeploymentAdmissionStore,
    )
    from releasetracker.versioning import SELECTION_RULES_VERSION

    admission = DeploymentAdmissionStore(store)
    old = resolved[0]
    alias, digest = old["target"]
    changed = "sha256:" + ("b" * 64 if digest != "sha256:" + "b" * 64 else "c" * 64)
    image = "nginx:" + alias
    bindings = [b.model_dump(mode="json") for b in ex.service_bindings]
    config = {
        "current_services": {b["service"]: image for b in bindings},
        "spec": {
            "template": {
                "spec": {
                    "containers": [
                        {
                            "name": b["service"],
                            "image": image,
                            "imagePullPolicy": "Never",
                        }
                        for b in bindings
                    ]
                }
            }
        },
    }
    h = configuration_state(store, config)
    proof = tuple(
        dict(
            service=b["service"],
            source_id=old["source_id"],
            channel_name=old["channel"],
            target=[alias, digest],
            same_artifact=True,
        )
        for b in bindings
    )
    ev = TargetEvidence(
        "fixture-cluster",
        "fixture-workload",
        config,
        ({},),
        "workload_images",
        version_evidence=proof,
        configuration_hash=h,
        desired_configuration_hash=h,
    )
    p = dict(
        executor_id=ex.id,
        config_identity=await DeployTasks(store, None).identity(ex),
        policy_bindings=bindings,
        selection_revision=SELECTION_RULES_VERSION,
        auto_update_policy="all",
        manual=True,
        targets=[old],
    )

    async def enqueue(payload, key):
        return await store.tasks.enqueue(
            kind="deploy",
            resource_key="deployment-mutations",
            dedupe_key=key,
            trigger_mode="manual" if payload["manual"] else "automatic",
            target_label="fixture",
            payload=payload,
            now=100,
        )

    first = await enqueue(p, "fixture-prior")
    c = await store.tasks.claim("deploy", now=101)
    assert c and c["id"] == first["id"]
    plan = await admission.stage(c, ev, now=101)
    assert plan["state"] == "pending"
    await admission.approve(
        c["id"], plan["id"], plan["fingerprint"], "fixture-admin", now=103
    )
    c = await store.tasks.claim("deploy", now=104)
    assert c
    marker = managed_markers(
        await admission.installation_id(), plan["target_id"], c["id"]
    )
    ev = replace(ev, markers=(marker,))
    await admission.mark_applied(c, ev, now=104)
    await store.tasks.finish(
        c,
        "succeeded",
        result={"mutation_started": True, "mutation_complete": True},
        now=105,
    )
    second = await enqueue(
        p | {"manual": False, "targets": [old | {"target": [alias, changed]}]},
        "fixture-republication",
    )
    c = await store.tasks.claim("deploy", now=106)
    assert c["id"] == second["id"]
    from copy import deepcopy
    from releasetracker.services.recovery_diff import changed_lines

    desired = deepcopy(config)
    for container in desired["spec"]["template"]["spec"]["containers"]:
        container["imagePullPolicy"] = "Always"
    lines, truncated = changed_lines(config, desired)
    assert (
        not truncated
        and len(lines) == 2 * len(bindings)
        and all(row["path"].endswith("/imagePullPolicy") for row in lines)
    )
    review = replace(
        ev,
        version_evidence=tuple(
            x | {"target": [alias, changed], "same_artifact": False, "aliases": [alias]}
            for x in proof
        ),
        desired_configuration_hash=configuration_state(store, desired),
        configuration_diff={
            "scope": "workload_spec",
            "truncated": truncated,
            "lines": lines,
        },
    )
    next_plan = await admission.stage(c, review, now=106)
    assert (
        next_plan["state"] == "approved"
        and next_plan["approved_by"] == "managed_baseline"
    ), (next_plan["state"], next_plan["reason"])
    # This case verifies approval only; release its lease before testing SSH recovery.
    await store.tasks.finish(c, "skipped", now=107)
    print(
        "1.1.19 managed-baseline approval accepted a Never-to-Always workload diff with a republished tag; synthetic evidence, no write"
    )


asyncio.run(main())
