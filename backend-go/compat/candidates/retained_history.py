"""Run real 1.1.19 retention before replaying unchanged and changed observations."""

import asyncio
import json
import subprocess

from releasetracker.models import (
    Credential,
    AggregateTracker,
    Release,
    ReleaseChannel,
    TrackerSource,
)
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage import sqlite_selection as selection
from releasetracker.storage.sqlite import SQLiteStorage


async def run():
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
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="history",
                sources=[
                    TrackerSource(
                        source_key="registry",
                        source_type="container",
                        source_config={
                            "image": "nginx",
                            "registry": "registry.invalid",
                        },
                        release_channels=[
                            ReleaseChannel(
                                release_channel_key="stable",
                                name="stable",
                                type="release",
                            )
                        ],
                    )
                ],
            )
        )
        (src,) = tracker.sources
        db = await store._get_connection()
        setting = "system.release_history_retention_count"
        await store.set_setting(setting, "1")
        releases = [
            Release(
                tracker_name="history",
                tracker_type="container",
                channel_name="stable",
                name=v,
                tag_name=v,
                version=v,
                commit_sha="sha256:" + c * 64,
                url="",
            )
            for v, c in [("1.0", "a"), ("2.0", "b"), ("3.0", "c")]
        ]
        fetch = await store.create_source_fetch_run(src.id, trigger_mode="manual")
        await store.append_source_history_for_run(
            fetch, src, releases, aggregate_tracker_id=tracker.id
        )
        await store.finalize_source_fetch_run(
            fetch, status="success", fetched_count=3, filtered_in_count=3
        )
        for item in releases:
            sid = await store.get_source_release_history_id(src.id, item.commit_sha)
            await store.upsert_tracker_release_history(
                tracker.id,
                item,
                primary_source_release_history_id=sid,
                source_type="container",
            )
        await selection.save_candidates(
            store, src, releases, listed_tags=[r.tag_name for r in releases]
        )
        await selection.refresh_selections(store, tracker)
        await store.refresh_tracker_current_releases(
            tracker.id, releases[-1:], source_type="container"
        )
        await db.commit()
        removed = await store.cleanup_release_history(
            tracker_name="history", reclaim=False
        )
        kept = [
            r.tag_name
            for r in await store.get_tracker_release_history_releases(tracker.id)
        ]
        bound, initialized = await selection.bound_selection(store, src, "stable")
        assert initialized and bound.tag_name == "3.0" and kept == ["3.0"], (
            kept,
            removed,
        )
        assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        page = await trackers.get_tracker_current_view(tracker.name, store)
        latest = page["latest_release"]
        assert latest["digest"] == bound.artifact_digest
        summary = dict(
            kept=kept,
            page={k: latest[k] for k in ("version", "digest")},
            deleted=removed["tracker_release_history_deleted"],
            target=bound.tag_name,
            source_id=src.id,
        )
        assert summary["deleted"] == 2
        a, b, _ = releases
        changed = a.model_copy(update={"commit_sha": "sha256:" + "d" * 64})
        cases = []
        for name, batch, quota, unconfirmed in [
            ("same-pages", releases, 1, False),
            (
                "non-identity-metadata",
                [a.model_copy(update={"body": "edited"})],
                1,
                False,
            ),
            ("moved-digest", [changed], 1, False),
            ("new-version", [a.model_copy(update={"version": "1.0.1"})], 1, False),
            (
                "new-tag",
                [a.model_copy(update={"tag_name": "0.9", "version": "0.9"})],
                1,
                False,
            ),
            ("unconfirmed-pointer", [b], 1, True),
            ("different-quota", releases, 3, False),
        ]:
            await store.set_setting(setting, str(quota))
            if unconfirmed:
                await db.execute(
                    "UPDATE source_current_candidates SET confirmed=0 WHERE tracker_source_id=? AND tag_name=?",
                    (src.id, b.tag_name),
                )
            admitted = await selection.audit_changes(store, src, batch)
            cases.append(
                dict(
                    name=name,
                    quota=quota,
                    unconfirmed=unconfirmed,
                    items=[
                        r.model_dump(
                            mode="json",
                            include={
                                "name",
                                "version",
                                "tag_name",
                                "commit_sha",
                                "body",
                            },
                        )
                        for r in batch
                    ],
                    admitted=[r.tag_name for r in admitted],
                )
            )
            if unconfirmed:
                await db.execute(
                    "UPDATE source_current_candidates SET confirmed=1 WHERE tracker_source_id=? AND tag_name=?",
                    (src.id, b.tag_name),
                )
        await store.set_setting(setting, "1")
        await db.commit()
        print(json.dumps(dict(summary=summary, cases=cases), sort_keys=True, indent=2))
    finally:
        await store.close()


asyncio.run(run())
