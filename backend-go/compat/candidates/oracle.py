"""Exercise the released current-candidate ledger independently of audit retention."""

import asyncio
import json
import shutil
import subprocess
import sys
from pathlib import Path

from releasetracker.models import (
    AggregateTracker,
    Release,
    ReleaseChannel,
    TrackerSource,
)
from releasetracker.paths import database_path, system_secrets_path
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
    results = []
    try:
        await store.initialize()
        db = await store._get_connection()
        for kind in ("container", "helm", "gitlab"):
            config = (
                {"image": "nginx", "registry": "registry.invalid"}
                if kind == "container"
                else {"repo": "https://helm.invalid", "chart": "demo"}
                if kind == "helm"
                else {"project": "group/demo"}
            )
            tracker = await store.create_aggregate_tracker(
                AggregateTracker(
                    name="ledger-" + kind,
                    sources=[
                        TrackerSource(
                            source_key="main",
                            source_type=kind,
                            source_config=config,
                            release_channels=[
                                ReleaseChannel(
                                    name="stable",
                                    release_channel_key="stable",
                                    type="release",
                                )
                            ],
                        )
                    ],
                )
            )
            source = tracker.sources[0]

            async def record(name, listed, items):
                releases = [
                    Release(
                        tracker_name=tracker.name,
                        tracker_type=kind,
                        name=item["tag_name"],
                        url="",
                        version=item.get("version", item["tag_name"]),
                        **{k: v for k, v in item.items() if k != "version"},
                    )
                    for item in items
                ]
                await selection.save_candidates(
                    store, source, releases, listed_tags=listed
                )
                await selection.refresh_selections(store, tracker)
                rows = await (
                    await db.execute(
                        "SELECT tag_name, confirmed, listed, payload FROM source_current_candidates WHERE tracker_source_id=? ORDER BY tag_name",
                        (source.id,),
                    )
                ).fetchall()
                inventory = []
                for row in rows:
                    data = json.loads(row["payload"])
                    inventory.append(
                        {
                            "tag": row["tag_name"],
                            "listed": bool(row["listed"]),
                            "confirmed": bool(row["confirmed"]),
                            **{
                                k: data[k]
                                for k in (
                                    "version",
                                    "app_version",
                                    "chart_version",
                                    "artifact_digest",
                                    "commit_sha",
                                    "registry_pushed_at",
                                    "prerelease",
                                )
                            },
                        }
                    )
                (snap,) = await selection.snapshots(store, tracker.id)
                shown = (
                    json.loads(snap["release_payload"])
                    if snap["release_payload"]
                    else None
                )
                bound, initialized = await selection.bound_selection(
                    store, source, "stable"
                )
                assert initialized
                results.append(
                    dict(
                        name=name,
                        kind=kind,
                        listed=listed,
                        items=items,
                        inventory=inventory,
                        state=snap["state"],
                        reason=snap["reason"],
                        shown=shown["tag_name"] if shown else None,
                        logical=shown["logical_version"] if shown else None,
                        aliases=shown["aliases"] if shown else [],
                        bound=bound.tag_name if bound else None,
                    )
                )

            a, b = ("sha256:" + c * 64 for c in "ab")
            if kind == "container":
                await record("empty-list", [], [])
                await record("list-without-probes", ["1.0", "stable", "2.0-rc1"], [])
                await record(
                    "alias-proof",
                    None,
                    [
                        {
                            "tag_name": "1.0",
                            "commit_sha": a,
                            "aliases": ["stable"],
                            "registry_pushed_at": "2025-01-02T00:00:00Z",
                        }
                    ],
                )
                await record(
                    "failed-lookup",
                    None,
                    [{"tag_name": "1.0", "candidate_confirmed": False}],
                )
                await record("moved-tag", None, [{"tag_name": "1.0", "commit_sha": b}])
                await record("keep-last-display-not-target", ["1.0", "8.0"], [])
                await record(
                    "same-version-conflict",
                    ["1.0", "1.0.0"],
                    [{"tag_name": "1.0.0", "commit_sha": a}],
                )
                await record("new-highest-unprobed", ["1.0", "9.0"], [])
                await record(
                    "unorderable", ["latest"], [{"tag_name": "latest", "commit_sha": b}]
                )
                await record(
                    "mixed-families",
                    ["svc-1", "image-2"],
                    [
                        {"tag_name": "svc-1", "commit_sha": b},
                        {"tag_name": "image-2", "commit_sha": a},
                    ],
                )
                await record("removed-from-inventory", [], [])
            elif kind == "helm":
                await record(
                    "chart-ledger",
                    None,
                    [
                        {
                            "tag_name": "2.0.0",
                            "version": "1.0",
                            "app_version": "1.0",
                            "chart_version": "2.0.0",
                            "commit_sha": "ABC",
                        },
                        {
                            "tag_name": "1.0.0",
                            "version": "9.0",
                            "chart_version": "1.0.0",
                            "app_version": "9.0",
                        },
                    ],
                )
            else:
                await record(
                    "release-ledger",
                    None,
                    [
                        {
                            "tag_name": "1.0",
                            "commit_sha": "abc",
                            "logical_version": "1.0.3",
                        }
                    ],
                )
                await record(
                    "same-artifact-display-label",
                    None,
                    [{"tag_name": "1.0", "commit_sha": "abc"}],
                )
                await record("empty-release-page", None, [])
                await record(
                    "new-release-page", None, [{"tag_name": "2.0", "commit_sha": "def"}]
                )
        assert not (
            await (
                await db.execute("SELECT count(*) FROM tracker_release_history")
            ).fetchone()
        )[0]
    finally:
        await store.close()
    print(json.dumps(results, sort_keys=True, indent=2))


async def verify_go():
    data = database_path().parent
    shutil.copyfile("/replay/system-secrets.json", system_secrets_path())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    steps = json.loads(Path("/expected.json").read_text())
    for i, step in enumerate(steps):
        path = data / f"{i:02}.db"
        shutil.copyfile(Path("/replay") / path.name, path)
        store = SQLiteStorage(str(path), keys)
        try:
            db = await store._get_connection()
            assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
            sid = {"container": 17, "helm": 18, "gitlab": 19}[step["kind"]]
            src = await store.get_tracker_source(sid)
            (snap,) = [
                r
                for r in await selection.snapshots(store, 72)
                if r["tracker_source_id"] == sid
            ]
            payload = (
                Release.model_validate_json(snap["release_payload"])
                if snap["release_payload"]
                else None
            )
            bound, initialized = await selection.bound_selection(store, src, "stable")
            actual = [
                snap["state"],
                snap["reason"],
                payload.tag_name if payload else None,
                payload.logical_version if payload else None,
                payload.aliases if payload else [],
                bound.tag_name if bound else None,
            ]
            expected = [
                step[k]
                for k in ("state", "reason", "shown", "logical", "aliases", "bound")
            ]
            assert initialized and actual == expected, (step["name"], actual, expected)
        finally:
            await store.close()
    print(
        json.dumps({"released_reader_steps": len(steps), "foreign_key_violations": 0})
    )


asyncio.run(verify_go() if sys.argv[1:] == ["--verify-go"] else run())
