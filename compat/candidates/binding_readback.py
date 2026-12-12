"""Read Go snapshots with released binding and desired-state code. Never run a worker."""

import asyncio
import json
from pathlib import Path
import shutil

from releasetracker.config import (
    ExecutorConfig,
    ExecutorServiceBinding,
    RuntimeConnectionConfig,
)
from releasetracker.executor_trigger import enqueue_executor_binding_targets
from releasetracker.models import AggregateTracker, Release, TrackerSource
from releasetracker.storage import sqlite_selection
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.deploy_tasks import DeployTasks
from releasetracker.services.deployment_targets import resolve_deployment_targets
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def capture_request(store, executor, revision, label, *, manual=False):
    """Capture the released request before persistence, not by reading an existing task."""
    from unittest.mock import AsyncMock, patch
    from releasetracker.services.deployment_readiness import snapshot_readiness_profile
    from releasetracker.services.mutation_scope import mutation_resource_key

    service = DeployTasks(store, None)
    inputs = dict(
        identity=await service.identity(executor),
        resource_key=await mutation_resource_key(store, None, executor),
        health=await snapshot_readiness_profile(store, executor),
    )
    capture = AsyncMock(return_value={"id": 1, "state": "queued"})
    with patch.object(store.tasks, "enqueue", capture):
        await service.enqueue(executor.id, manual=manual, desired_revision=revision)
    assert capture.await_count == 1, label
    request = capture.await_args.kwargs.copy()
    request["payload"] = json.dumps(request["payload"], sort_keys=True)
    return dict(inputs=inputs, request=request)


async def repeated_revision(original, keys):
    """Drive released selection and dispatch; synthesize terminal receipts, never run an adapter."""
    import sys

    root = database_path().parent / "repeat-history"
    root.mkdir()
    path = root / "releases.db"
    db = await original._get_connection()
    await db.execute("VACUUM INTO ?", (str(path),))
    shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
    store = SQLiteStorage(str(path), keys)
    try:
        db = await store._get_connection()
        await db.execute("DELETE FROM executor_desired_state")
        await db.commit()
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="returning-image",
                sources=[
                    TrackerSource(
                        source_key="registry",
                        source_type="container",
                        source_config={
                            "image": "nginx",
                            "registry": "registry.invalid",
                        },
                    )
                ],
            )
        )
        source = tracker.sources[0]
        eid = await store.save_executor_config(
            ExecutorConfig(
                name="returning-container",
                runtime_type="docker",
                runtime_connection_id=1,
                tracker_name=tracker.name,
                tracker_source_id=source.id,
                channel_name="stable",
                update_mode="immediate",
                target_ref={"mode": "container", "container_name": "fixture-nginx"},
            )
        )
        executor = await store.get_executor_config(eid)
        service = DeployTasks(store, None)
        revisions = []
        ids = []
        for i, d in enumerate(("a", "b", "a")):
            digest = "sha256:" + d * 64
            release = Release(
                tracker_name=tracker.name,
                tracker_type="container",
                tag_name="1.0",
                version="1.0",
                name="release",
                url="",
                commit_sha=digest,
            )
            await sqlite_selection.save_candidates(
                store, source, [release], listed_tags=["1.0"]
            )
            await sqlite_selection.refresh_selections(store, tracker)
            assert await enqueue_executor_binding_targets(
                store, executor, tracker_name=tracker.name
            )
            state = await store.get_executor_desired_state(eid)
            assert state.pending
            revisions.append(state.desired_state_revision)
            if i == 2:
                assert (
                    revisions[0] == revisions[2] != revisions[1]
                    and state.last_completed_revision == revisions[1]
                )
                dest = database_path().parent / "return-to-a"
                dest.mkdir()
                await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
                shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
            assert await service.dispatch_pending() == 1
            task = await store.tasks.claim("deploy")
            if i < 2:
                assert task and task["payload"]["targets"][0]["target"] == [
                    "1.0",
                    digest,
                ]
                ids.append(task["id"])
                assert await store.tasks.start_attempt(task)
                assert await store.tasks.finish(
                    task, "succeeded", result={"mutation_started": True}
                )
                await service.finished(await store.tasks.get(task["id"]))
            else:
                completed = await store.get_executor_desired_state(eid)
                assert completed.last_completed_revision == revisions[0]
                receipt = await store.tasks.by_trigger(
                    f"desired:{eid}:{revisions[0]}:{await service.identity(executor)}"
                )
                assert receipt["id"] == ids[0] and receipt["state"] == "succeeded"
                assert (
                    task is None
                    and not (await store.get_executor_desired_state(eid)).pending
                )
        count = (
            await (
                await db.execute("SELECT count(*) FROM tasks WHERE kind='deploy'")
            ).fetchone()
        )[0]
        assert count == 2 and ids[0] != ids[1]
        print(
            "released A -> B -> A: two synthetic successful tasks, returning A marked completed without a third task",
            file=sys.stderr,
        )
    finally:
        await store.close()


async def extra_bindings(store):
    sources = []
    for kind, config in [
        ("helm", {"repo": "https://charts.invalid", "chart": "example"}),
        ("container", {"registry": "registry.invalid", "image": "nginx"}),
    ]:
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="other-" + kind,
                sources=[
                    TrackerSource(
                        source_key="main", source_type=kind, source_config=config
                    )
                ],
            )
        )
        source = tracker.sources[0]
        sources.append(source.id)
        tag = "2.0.0" if kind == "helm" else "1.0"
        release = Release(
            tracker_name=tracker.name,
            tracker_type=kind,
            tag_name=tag,
            version="1.0",
            name="release",
            url="",
            commit_sha="ABC" if kind == "helm" else "sha256:" + "e" * 64,
            app_version="1.0" if kind == "helm" else None,
            chart_version=tag if kind == "helm" else None,
        )
        await sqlite_selection.save_candidates(
            store, source, [release], listed_tags=[tag] if kind == "container" else None
        )
        await sqlite_selection.refresh_selections(store, tracker)
    assert (
        await store.create_runtime_connection(
            RuntimeConnectionConfig(
                name="offline-cluster",
                type="kubernetes",
                enabled=False,
                config={"in_cluster": True},
            )
        )
        == 2
    )
    cases = []
    for name, runtime, connection, tracker, ref, source, group in [
        (
            "single",
            "docker",
            1,
            "scope",
            {"mode": "container", "container_name": "nginx"},
            10,
            [],
        ),
        (
            "chart",
            "kubernetes",
            2,
            "other-helm",
            {"mode": "helm_release", "namespace": "demo", "release_name": "example"},
            sources[0],
            [],
        ),
        (
            "cross-tracker",
            "docker",
            1,
            "scope",
            {"mode": "docker_compose", "project": "two"},
            None,
            [
                ExecutorServiceBinding(
                    service="alpha", tracker_source_id=10, channel_name="stable"
                ),
                ExecutorServiceBinding(
                    service="omega", tracker_source_id=sources[1], channel_name="stable"
                ),
            ],
        ),
    ]:
        executor = ExecutorConfig(
            name=name,
            runtime_type=runtime,
            runtime_connection_id=connection,
            tracker_name=tracker,
            target_ref=ref,
            update_mode="immediate",
            tracker_source_id=source,
            channel_name="stable" if source else None,
            service_bindings=group,
        )
        eid = await store.save_executor_config(executor)
        executor = await store.get_executor_config(eid)
        manual = await resolve_deployment_targets(store, executor, manual=True)
        assert await enqueue_executor_binding_targets(
            store, executor, tracker_name=tracker
        ), name
        desired = await store.get_executor_desired_state(eid)
        targets = desired.desired_target["binding_targets"]
        assert len(targets) == (2 if group else 1)
        if group:
            assert [t["service"] for t in targets] == ["omega", "alpha"]
            assert not await enqueue_executor_binding_targets(
                store, executor, tracker_name="other-container"
            )
        if name == "chart":
            assert (
                targets[0]["chart_version"] == "2.0.0"
                and targets[0]["chart_digest"] == "abc"
                and targets[0]["digest"] is None
            ), targets
        cases.append(
            dict(
                phase=name,
                handoff=await capture_request(
                    store, executor, desired.desired_state_revision, name
                ),
                db=0,
                executor_id=eid,
                manual=manual,
                manual_request=(await capture_request(store, executor, None, name, manual=True))['request'],
                tracker=tracker,
                desired=desired.desired_target,
                revision=desired.desired_state_revision,
                targets=targets,
            )
        )
    return cases


async def run():
    replay = Path("/replay")
    shutil.copyfile(replay / "system-secrets.json", system_secrets_path())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    previous = None
    results = []
    for i, phase in enumerate(("baseline", "partial", "only-c", "only-a")):
        path = database_path().parent / str(i) / "releases.db"
        path.parent.mkdir()
        shutil.copyfile(system_secrets_path(), path.parent / "system-secrets.json")
        shutil.copyfile(replay / f"{i}.db", path)
        store = SQLiteStorage(str(path), keys)
        try:
            db = await store._get_connection()
            executor = await store.get_executor_config(1)
            go = await store.get_executor_desired_state(executor.id)
            assert go is not None
            await db.execute(
                "DELETE FROM executor_desired_state WHERE executor_id=?", (executor.id,)
            )
            await db.commit()
            if previous:
                await store.upsert_executor_desired_state(
                    executor_id=executor.id,
                    desired_state_revision=previous.desired_state_revision,
                    desired_target=previous.desired_target,
                )
            manual = await resolve_deployment_targets(store, executor, manual=True)
            tags = {item["source_id"]: item["target"] for item in manual}
            assert len(tags) == 3
            for source, v in (
                (10, ["1.0", None, None, "2.0"][i]),
                (11, "1.0"),
                (12, "1.0"),
            ):
                assert tags[source] == (
                    [v, f"sha256:{source * 10 + ord(v[0]):064x}"] if v else None
                ), (phase, source, tags)
            # Failed checks do not call the released enqueue function; successful unchanged checks do.
            changed = (
                None
                if phase == "partial"
                else await enqueue_executor_binding_targets(
                    store, executor, tracker_name="scope"
                )
            )
            current = await store.get_executor_desired_state(executor.id)
            assert (
                go.desired_target == current.desired_target
                and go.desired_state_revision == current.desired_state_revision
            ), phase
            services = [t["service"] for t in current.desired_target["binding_targets"]]
            assert services == (["b", "c"] if phase == "only-c" else ["a", "b", "c"]), (
                phase,
                services,
            )
            assert changed is (None if phase == "partial" else True)
            auto = await resolve_deployment_targets(
                store,
                executor,
                manual=False,
                desired_revision=current.desired_state_revision,
            )
            assert len(auto) == len(services)
            for target in auto:
                sid = target["source_id"]
                expected = tags[sid]
                if phase == "partial" and sid == 10:
                    assert expected is None
                    expected = ["1.0", f"sha256:{10 * 10 + ord('1'):064x}"]
                assert target["target"] == expected, (phase, sid, target, expected)
            if changed:
                assert not await enqueue_executor_binding_targets(
                    store, executor, tracker_name="scope"
                )
            assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
            # In two copies, persist the pending request but never claim or run it.
            queued_ids = None
            captured = await capture_request(
                store, executor, current.desired_state_revision, phase
            )
            if phase in {"partial", "only-c"}:
                tasks = DeployTasks(store, None)
                request = await tasks.enqueue(
                    executor.id,
                    manual=False,
                    desired_revision=current.desired_state_revision,
                )
                stored = await store.tasks.get(request["task_id"])
                assert stored["kind"] == "deploy" and stored["state"] == "queued"
                assert stored["payload"]["targets"] == auto
                assert [b["service"] for b in stored["payload"]["policy_bindings"]] == [
                    "a",
                    "b",
                    "c",
                ]
                queued_ids = [t["source_id"] for t in auto]
                assert queued_ids == ([10, 11, 12] if phase == "partial" else [11, 12])
                assert (
                    await tasks.enqueue(
                        executor.id,
                        manual=False,
                        desired_revision=current.desired_state_revision,
                    )
                    == request
                )
            assert (await (await db.execute("SELECT count(*) FROM tasks")).fetchone())[
                0
            ] == int(queued_ids is not None)
            results.append(
                dict(
                    phase=phase,
                    queued_source_ids=queued_ids,
                    handoff=captured,
                    tracker="scope",
                    desired=current.desired_target,
                    previous=previous.desired_target if previous else None,
                    previous_revision=previous.desired_state_revision
                    if previous
                    else None,
                    db=i,
                    changed=changed,
                    services=services,
                    revision=current.desired_state_revision,
                    targets=current.desired_target["binding_targets"],
                    manual=manual,
                    manual_request=(await capture_request(store, executor, None, phase, manual=True))['request'],
                    executor_id=executor.id,
                )
            )
            if i == 0:
                await repeated_revision(store, keys)
            previous = current
            if i == 0:
                results.extend(await extra_bindings(store))
        finally:
            await store.close()
    print(json.dumps(results, sort_keys=True, indent=2))


asyncio.run(run())
