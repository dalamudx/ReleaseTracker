"""Record fetch enqueue and drift through the released service, without a scheduler or any network operation."""

import asyncio
import json
import shutil
import subprocess
from pathlib import Path
from types import SimpleNamespace
from releasetracker.services.repository_webhooks import (
    RepositoryWebhookInput,
    RepositoryEvent,
)
from releasetracker.webhook_scheduler import RepositoryWebhookScheduler
from releasetracker.models import (
    AggregateTracker,
    TrackerSource,
    ReleaseChannel,
    Credential,
)
from releasetracker.services.fetch_tasks import FetchTasks
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.storage.sqlite import SQLiteStorage


async def run():
    root = Path("/replay")
    path = database_path()
    assert not path.exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(path), keys)
    try:
        await store.initialize()
        await store.create_credential(
            Credential(name="pair-proof", type="github", token="synthetic-pair-proof")
        )
        t = await store.create_aggregate_tracker(
            AggregateTracker(
                name="多源",
                description="before",
                sources=[
                    TrackerSource(
                        source_key="upstream",
                        source_type="github",
                        credential_name="pair-proof",
                        source_config={"repo": "org/demo"},
                        release_channels=[
                            ReleaseChannel(
                                release_channel_key="stable",
                                name="stable",
                                type="release",
                            )
                        ],
                    ),
                    TrackerSource(
                        source_key="image",
                        source_type="container",
                        source_config={
                            "image": "nginx",
                            "registry": "registry.invalid",
                        },
                    ),
                    TrackerSource(
                        source_key="off",
                        source_type="gitea",
                        source_config={"repo": "org/off"},
                        enabled=False,
                    ),
                ],
            )
        )
        ids = [s.id for s in t.sources]
        db = await store._get_connection()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        service = FetchTasks(store, None)
        steps = []

        async def submit(label, mode, source_ids=None, **args):
            try:
                r = await service.enqueue(
                    t.name, trigger_mode=mode, source_ids=source_ids, **args
                )
            except ValueError as e:
                steps.append(
                    dict(
                        label=label,
                        mode=mode,
                        sources=source_ids,
                        args=args,
                        error=str(e),
                    )
                )
                return None
            row = await (
                await db.execute(
                    "SELECT id,payload,resource_key,dedupe_key,attempts,max_retries FROM tasks WHERE id=?",
                    (r["task_id"],),
                )
            ).fetchone()
            steps.append(
                dict(
                    label=label,
                    mode=mode,
                    sources=source_ids,
                    args=args,
                    task=dict(row),
                )
            )
            return r["task_id"]

        first = await submit("manual-all", "manual")
        assert await submit("manual-repeat", "manual") == first
        scheduled = await submit("scheduled-all", "scheduled")
        assert scheduled != first
        claimed = await store.tasks.claim("fetch")
        assert claimed["id"] == first
        assert await submit("manual-running", "manual") == first
        partial = await submit("manual-subset", "manual", [ids[1], ids[1]])
        assert partial != first
        args = dict(
            request_ids=[8, 4],
            priority_aliases=["latest", "1.0"],
            trigger_key="webhook-requests:8,4",
            initial_attempts=1,
            max_retries=3,
        )
        hook = await submit("webhook-subset", "webhook", [ids[1]], **args)
        assert (
            hook != partial
            and await submit("webhook-repeat", "webhook", [ids[1]], **args) == hook
        )
        for name, selected in [
            ("disabled", [ids[2]]),
            ("missing", [999]),
            ("empty", []),
        ]:
            assert await submit(name, "manual", selected) is None
        assert await service.context(await store.tasks.get(partial)) is not None
        await db.execute(
            "UPDATE aggregate_trackers SET description='after' WHERE id=?", (t.id,)
        )
        await db.commit()
        assert await service.context(await store.tasks.get(partial)) is None
        assert await submit("after-edit", "manual", [ids[1]]) != partial
        count = (
            await (await db.execute("SELECT count(*) FROM task_triggers")).fetchone()
        )[0]
        (root / "steps.json").write_text(json.dumps(dict(steps=steps, triggers=count)))
        print(
            f"{len(steps)} released fetch ingress cases; {count} triggers; drift supersedes the old context"
        )
        # A real persisted delivery, including its linked container source, then ordinary admin edits.
        pair = await store.create_aggregate_tracker(
            AggregateTracker(
                name="hook-check",
                sources=[
                    TrackerSource(
                        source_key="repo",
                        source_type="github",
                        source_config={"repo": "org/check"},
                    ),
                    TrackerSource(
                        source_key="image",
                        source_type="container",
                        source_config={
                            "registry": "registry.invalid",
                            "image": "nginx",
                        },
                    ),
                ],
            )
        )
        repo, image = pair.sources
        data = RepositoryWebhookInput(
            tracker_source_id=repo.id,
            provider="github",
            enabled=True,
            secret="synthetic-receipt-proof",
            linked_source_ids=[image.id],
        )
        hook = await store.webhooks.save(data)
        event = RepositoryEvent(
            kind="workflow",
            action="success",
            ref="refs/tags/v1.2.3",
            repository={"full_name": "org/check"},
        )
        await store.webhooks.receive(
            hook, "fixture-workflow", "fixture-body", event, "", now=1
        )
        scheduler = RepositoryWebhookScheduler(store, None, None)
        scheduler.fetch_tasks = FetchTasks(
            store, SimpleNamespace(_manual_checks_in_progress=set())
        )
        dispatch = root / "dispatch"
        dispatch.mkdir()
        await db.execute("VACUUM INTO ?", (str(dispatch / "releases.db"),))
        shutil.copyfile(system_secrets_path(), dispatch / "system-secrets.json")
        await scheduler.tick()
        task = await store.tasks.claim("fetch")
        assert (
            task["payload"]["tracker_name"] == "hook-check"
            and len(task["payload"]["request_ids"]) == 2
        )
        row = await (
            await db.execute(
                "SELECT id,payload,dedupe_key FROM tasks WHERE id=?", (task["id"],)
            )
        ).fetchone()
        (dispatch / "expected.json").write_text(json.dumps(dict(row)))

        async def snapshot(label, expected):
            receipts = await scheduler.fetch_tasks.requests(task)
            assert len(receipts) == (0 if label == "hook-deleted" else 2)
            persisted = await store.tasks.get(task["id"])
            assert persisted["state"] == "running" and persisted["attempts"] == 0
            decision = await scheduler.fetch_tasks.prepare(task)
            assert (decision.code if decision else None) == expected
            dest = root / label
            dest.mkdir()
            await db.execute("VACUUM INTO ?", (str(dest / "releases.db"),))
            shutil.copyfile(system_secrets_path(), dest / "system-secrets.json")
            print(f"released {label}: {expected or 'eligible'}")

        await snapshot("hook-active", None)
        await store.webhooks.save(
            data.model_copy(update={"enabled": False}), hook["id"]
        )
        await snapshot("hook-disabled", "configuration_changed")
        await store.webhooks.delete(hook["id"])
        await snapshot("hook-deleted", None)
    finally:
        await store.close()


asyncio.run(run())
