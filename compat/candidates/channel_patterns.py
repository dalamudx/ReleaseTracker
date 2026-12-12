"""Compare channel preview, persisted selection, and the released deployment evidence predicate."""

import asyncio
import json
import subprocess
from unittest.mock import AsyncMock

from fastapi import HTTPException
from releasetracker.models import Release
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers
from releasetracker.services.deployment_version_evidence import channel_accepts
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
        tags = ["1.0", "2.00"]
        out = []
        for name, pattern in [
            ("ordinary", r"^2\.00$"),
            ("backreference", r"^2\.(\d)\1$"),
            ("assertion", r"^2\.(?=00)\d+$"),
            ("invalid-bracket", "["),
            ("excess-repeat", "a{300}"),
            ("nonmatching", "^stable$"),
        ]:
            channel = dict(name="stable", type="release", exclude_pattern=pattern)
            payload = trackers.AggregateTrackerPayload(
                name=name,
                primary_changelog_source_key="registry",
                sources=[
                    dict(
                        source_key="registry",
                        source_type="container",
                        source_config={
                            "image": "nginx",
                            "registry": "registry.invalid",
                        },
                        release_channels=[
                            dict(release_channel_key="stable", **channel)
                        ],
                    )
                ],
            )
            # The production save route performs its normal database writes; no scheduler or worker is started.
            await trackers.create_tracker(payload, store, AsyncMock())
            tracker = await store.get_aggregate_tracker(name)
            (src,) = tracker.sources
            try:
                result = await trackers.preview_version_order(
                    trackers.VersionPreviewPayload(channel=channel, tags=tags), None
                )
                preview = result["selected"]
                code = 200
            except HTTPException as exc:
                preview = None
                code = exc.status_code
            items = [
                Release(
                    tracker_name=name,
                    tracker_type="container",
                    version=tag,
                    tag_name=tag,
                    name=tag,
                    url="",
                    commit_sha="sha256:" + c * 64,
                )
                for tag, c in zip(tags, "ab", strict=True)
            ]
            await selection.save_candidates(store, src, items, listed_tags=tags)
            await selection.refresh_selections(store, tracker)
            (row,) = await selection.snapshots(store, tracker.id)
            bound, initialized = await selection.bound_selection(store, src, "stable")
            assert initialized
            page = await trackers.get_tracker_current_view(name, store)
            out.append(
                dict(
                    name=name,
                    tags=tags,
                    exclude=pattern,
                    saved=src.release_channels[0].exclude_pattern == pattern,
                    preview_status=code,
                    preview=preview,
                    state=row["state"],
                    page=page["latest_release"]["version"]
                    if page["latest_release"]
                    else None,
                    bound=bound.tag_name if bound else None,
                    evidence=[t for t in tags if channel_accepts(t, channel)],
                )
            )
        print(json.dumps(out, indent=2, sort_keys=True))
    finally:
        await store.close()


asyncio.run(run())
