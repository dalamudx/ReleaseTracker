"""Observe the released display/authorization boundary using only synthetic data, no worker."""

import asyncio
import json
import subprocess
import sys
from releasetracker.models import (
    AggregateTracker,
    TrackerSource,
    ReleaseChannel,
    Release,
)
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers, releases
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage import sqlite_selection
from releasetracker.executor_scheduler_target_resolution import (
    _resolve_tracker_latest_target_details_from_storage,
)


async def run():
    path = database_path()
    if sys.argv[1:] == ["--seed-copy"]:
        assert path.is_file()  # Only the private instance built by compat/fixture/oracle.py.
    else:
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
        if sys.argv[1:] == ["--seed-copy"]:
            # The earlier relational preflight fixture deliberately omits source settings.
            db = await store._get_connection()
            await db.execute("UPDATE aggregate_tracker_sources SET source_config=? WHERE id=1 AND source_key='registry' AND source_config='{}'", (json.dumps({'image':'nginx','registry':'registry.invalid'}),))
            await db.commit()
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="current-oracle",
                sources=[
                    TrackerSource(
                        source_key="镜像🚀<&>",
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
        source = tracker.sources[0]

        async def observe():
            current = await trackers.get_tracker_current_view(tracker.name, store)
            latest = await releases.get_latest_releases(store, tracker=tracker.name)
            target = await _resolve_tracker_latest_target_details_from_storage(
                store,
                tracker.name,
                "stable",
                tracker_source_id=source.id,
                tracker_source_type="container",
            )
            db = await store._get_connection()
            row = await (
                await db.execute(
                    "SELECT * FROM tracker_channel_selections WHERE aggregate_tracker_id=?",
                    (tracker.id,),
                )
            ).fetchone()
            proof = None
            if row:
                payload = json.loads(row["release_payload"] or "{}")
                proof = {
                    "source": source.model_dump(
                        mode="json", exclude={"created_at", "updated_at"}
                    ),
                    "config_hash": row["config_hash"],
                    "revision": row["revision"],
                    "key": row["channel_key"],
                    "state": row["state"],
                    "target": {
                        k: payload.get(k)
                        for k in (
                            "version",
                            "tag_name",
                            "artifact_digest",
                            "commit_sha",
                            "chart_version",
                            "logical_version",
                        )
                    },
                }
            return {
                "latest": [r["version"] for r in latest],
                "current_latest": (current["latest_release"] or {}).get("version"),
                "proof": proof,
                "selections": [
                    [s["state"], s["reason"]] for s in current["channel_selections"]
                ],
                "rows": [r["version"] for r in current["matrix"]["rows"]],
                "deploy_alias": target.deploy_alias if target else None,
            }

        report = {"empty": await observe()}
        digest = "sha256:" + "a" * 64
        item = Release(
            tracker_name=tracker.name,
            tracker_type="container",
            name="1.2.3",
            version="1.2.3",
            tag_name="1.2.3",
            url="https://registry.invalid/nginx",
            commit_sha=digest,
            artifact_digest=digest,
        )
        run_id = await store.create_source_fetch_run(source.id, trigger_mode="manual")
        await store.append_source_history_for_run(
            run_id, source, [item], aggregate_tracker_id=tracker.id
        )
        await store.finalize_source_fetch_run(
            run_id, status="success", fetched_count=1, filtered_in_count=1
        )
        await sqlite_selection.refresh_selections(store, tracker)
        report["ready"] = await observe()
        # A stopped copy can have an inventory generation newer than the persisted decision.
        db = await store._get_connection()
        await db.execute(
            "UPDATE source_inventory_scans SET updated_at=? WHERE tracker_source_id=?",
            ("2001-01-01T00:00:00", source.id),
        )
        await db.commit()
        report["inventory_mismatch"] = await observe()
        # Equal display versions from independent artifacts must not be mistaken for identical bound targets.
        multi = await store.create_aggregate_tracker(
            AggregateTracker(
                name="isolated-pair",
                sources=[
                    TrackerSource(
                        source_key="image-" + side,
                        source_type="container",
                        source_rank=rank,
                        source_config={
                            "image": "nginx" if rank == 0 else "haproxy",
                            "registry": "registry.invalid",
                        },
                        release_channels=[
                            ReleaseChannel(
                                release_channel_key="stable-" + side,
                                name="stable",
                                type="release",
                            )
                        ],
                    )
                    for rank, side in enumerate(("left", "right"))
                ],
            )
        )
        for idx, src in enumerate(multi.sources):
            d = "sha256:" + ("b" if idx == 0 else "c") * 64
            observed = item.model_copy(
                update={
                    "tracker_name": multi.name,
                    "commit_sha": d,
                    "artifact_digest": d,
                }
            )
            fetch = await store.create_source_fetch_run(src.id, trigger_mode="manual")
            await store.append_source_history_for_run(
                fetch, src, [observed], aggregate_tracker_id=multi.id
            )
            await store.finalize_source_fetch_run(
                fetch, status="success", fetched_count=1, filtered_in_count=1
            )
        await sqlite_selection.refresh_selections(store, multi)
        view = await trackers.get_tracker_current_view(multi.name, store)
        channels = {}
        for src in multi.sources:
            key = src.release_channels[0].release_channel_key
            filtered = await releases.get_latest_releases(
                store, tracker=multi.name, channel=key
            )
            selected, handled = await sqlite_selection.bound_selection(
                store, src, "stable"
            )
            resolved = await _resolve_tracker_latest_target_details_from_storage(
                store,
                multi.name,
                "stable",
                tracker_source_id=src.id,
                tracker_source_type="container",
            )
            channels[key] = {
                "page_digest": [row["digest"] for row in filtered],
                "bound_digest": selected.artifact_digest
                if selected and handled
                else None,
                "executor_digest": resolved.digest if resolved else None,
                "page_source": [
                    row["primary_source"]["source_key"] for row in filtered
                ],
            }
        report["two_sources"] = {
            "channels": channels,
            "matrix": [
                {
                    k: row[k]
                    for k in ("version", "digest", "channel_keys", "selection_state")
                }
                for row in view["matrix"]["rows"]
            ],
        }
        if sys.argv[1:] == ["--seed-copy"]:
            legacy = await store.create_aggregate_tracker(AggregateTracker(
                name="legacy-view", sources=[TrackerSource(
                    source_key="archive", source_type="container",
                    source_config={"image": "nginx", "registry": "registry.invalid"},
                    release_channels=[ReleaseChannel(release_channel_key="archive-channel",name="stable",type="release")],
                )]))
            src = legacy.sources[0]
            release = item.model_copy(update={"tracker_name":legacy.name, "channel_name":"stable"})
            fetch = await store.create_source_fetch_run(src.id, trigger_mode="manual")
            await store.append_source_history_for_run(fetch,src,[release],aggregate_tracker_id=legacy.id)
            await store.finalize_source_fetch_run(fetch,status="success",fetched_count=1,filtered_in_count=1)
            history_id = await store.get_source_release_history_id(src.id, release.commit_sha)
            assert history_id is not None
            await store.upsert_tracker_release_history(legacy.id,release,primary_source_release_history_id=history_id,source_type=src.source_type)
            await store.refresh_tracker_current_releases(legacy.id,[release],source_type=src.source_type)
            for table in ("tracker_channel_selections", "source_current_candidates", "source_inventory_scans"):
                await db.execute(f"DELETE FROM {table} WHERE tracker_source_id=?",(src.id,))
            await db.commit()
            legacy_view = await trackers.get_tracker_current_view(legacy.name,store)
            assert not legacy_view['channel_selections'] and len(legacy_view['matrix']['rows']) == 1
            assert legacy_view['latest_release']['digest'] == release.commit_sha
        return report
    finally:
        await store.close()


print(json.dumps(asyncio.run(run()), indent=2, sort_keys=True))
