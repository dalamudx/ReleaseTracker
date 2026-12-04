"""Run real 1.1.19 retention before replaying unchanged and changed observations."""

import asyncio
import json
import subprocess
import sys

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


async def protection(store, db, tracker_id):
    from releasetracker.storage.sqlite_retention_merged import prune_merged
    from releasetracker.storage.sqlite_retention_protection import protected_artifacts

    rows = await (
        await db.execute(
            "SELECT id,version,digest FROM tracker_release_history WHERE aggregate_tracker_id=? ORDER BY id",
            (tracker_id,),
        )
    ).fetchall()
    (first, _, _), (second, _, second_digest), (canonical, _, _) = rows
    tasks = [
        (
            "deploy",
            "queued",
            {"versions": [{"tracker_release_history_id": [first]}]},
            None,
        ),
        (
            "recover",
            "needs_attention",
            {},
            {"image": "registry.invalid/image@" + second_digest},
        ),
        ("fetch", "running", {"tracker_release_history_id": 999}, None),
        (
            "deploy",
            "failed",
            {"tracker_release_history_id": 998},
            {"digest": "ignored"},
        ),
    ]
    for kind, state, payload, result in tasks:
        await db.execute(
            "INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,result,state,max_retries,due_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,0,0,0,0)",
            (
                kind,
                state,
                state,
                state,
                json.dumps(payload),
                json.dumps(result) if result else None,
                state,
            ),
        )
    await db.commit()
    if "--export" in sys.argv:
        import sqlite3
        import shutil
        from contextlib import closing

        with (
            closing(sqlite3.connect(database_path())) as src,
            closing(sqlite3.connect("/replay/releases.db")) as dest,
        ):
            src.backup(dest)
        shutil.copyfile(system_secrets_path(), "/replay/system-secrets.json")
    merged = {}
    for phase, settle in [
        ("both", ()),
        ("recover-only", ("queued",)),
        ("settled", ("queued", "needs_attention")),
    ]:
        await db.execute("SAVEPOINT merged")
        for state in settle:
            await db.execute(
                "UPDATE tasks SET state='succeeded' WHERE state=?", (state,)
            )
        # The digest-referenced child (2.0) must keep its merged parent (1.0), even after deploy settles.
        await db.executemany(
            "UPDATE tracker_release_history SET merged_into_tracker_release_history_id=? WHERE id=?",
            [(canonical, first), (first, second)],
        )
        snapshot = await protected_artifacts(store)
        deleted, protected = await prune_merged(store, tracker_id, *snapshot)
        keep = [
            r[0]
            for r in await (
                await db.execute(
                    "SELECT version FROM tracker_release_history WHERE aggregate_tracker_id=? ORDER BY id",
                    (tracker_id,),
                )
            ).fetchall()
        ]
        assert keep == (["3.0"] if phase == "settled" else ["1.0", "2.0", "3.0"])
        assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        merged[phase] = dict(kept=keep, protected=protected, deleted=deleted)
        await db.execute("ROLLBACK TO merged")
        await db.execute("RELEASE merged")
    out = []
    for phase, change, expect in [
        ("both", None, ["1.0", "2.0", "3.0"]),
        ("recover-only", "queued", ["2.0", "3.0"]),
        ("settled", "needs_attention", ["3.0"]),
    ]:
        if change:
            await db.execute(
                "UPDATE tasks SET state='succeeded' WHERE state=?", (change,)
            )
            await db.commit()
        before = await (await db.execute("SELECT * FROM tasks ORDER BY id")).fetchall()
        ids, artifacts = await protected_artifacts(store)
        summary = await store.cleanup_release_history(
            tracker_name="history", reclaim=False
        )
        kept = sorted(
            r.tag_name
            for r in await store.get_tracker_release_history_releases(tracker_id)
        )
        assert kept == expect, kept
        assert (
            before
            == await (await db.execute("SELECT * FROM tasks ORDER BY id")).fetchall()
        )
        assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        out.append(
            dict(
                phase=phase,
                tasks=[
                    dict(
                        kind=r["kind"],
                        state=r["state"],
                        payload=json.loads(r["payload"]),
                        result=json.loads(r["result"]) if r["result"] else None,
                    )
                    for r in before
                ],
                protected_ids=sorted(ids),
                protected_artifacts=sorted(artifacts),
                kept=kept,
                deleted=summary["tracker_release_history_deleted"],
                merged=merged[phase],
            )
        )
    print(json.dumps(out, sort_keys=True, indent=2))


async def quota_cases(keys, tracker_id, source_id):
    from contextlib import closing
    from pathlib import Path
    import shutil
    import sqlite3

    def backup(src, dest):
        with (
            closing(sqlite3.connect(src)) as reader,
            closing(sqlite3.connect(dest)) as writer,
        ):
            reader.backup(writer)

    summary = {}
    for case in (
        "overlap",
        "separate",
        "legacy",
        "latest-run",
        "two-sources",
        "old-current",
        "uninitialized-current",
        "stale-selection",
        "parent-outside-quota",
    ):
        directory = Path("/replay") / case
        directory.mkdir()
        path = directory / "oracle.db"
        backup(database_path(), path)
        other = SQLiteStorage(str(path), keys)
        try:
            db = await other._get_connection()
            if case in ("overlap", "separate"):
                channels = [
                    dict(
                        name="stable" if key == "all" else "beta",
                        release_channel_key=key,
                        type="release",
                        include_pattern=pattern,
                    )
                    for key, pattern in [
                        ("all", "^[123]"),
                        ("subset", "^[23]" if case == "overlap" else "^2"),
                    ]
                ]
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json(?)) WHERE id=?",
                    (json.dumps(channels), source_id),
                )
            elif case == "legacy":
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json('[]')) WHERE id=?",
                    (source_id,),
                )
                await db.execute(
                    "UPDATE source_release_history SET raw_payload=json_set(raw_payload,'$.channel_name','old') WHERE tag_name='1.0'"
                )
            elif case == "stale-selection":
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels[0].include_pattern','^1') WHERE id=?",
                    (source_id,),
                )
                await selection.refresh_selections(
                    other, await other.get_aggregate_tracker("history")
                )
                await db.execute(
                    "UPDATE aggregate_tracker_sources SET source_config=json_remove(source_config,'$.release_channels[0].include_pattern') WHERE id=?",
                    (source_id,),
                )
            elif case in ("old-current", "uninitialized-current"):
                releases = await other.get_tracker_release_history_releases(tracker_id)
                await other.refresh_tracker_current_releases(
                    tracker_id,
                    [next(r for r in releases if r.tag_name == "1.0")],
                    source_type="container",
                )
                if case == "uninitialized-current":
                    await db.execute(
                        "DELETE FROM tracker_channel_selections WHERE aggregate_tracker_id=?",
                        (tracker_id,),
                    )
                    await db.execute(
                        "DELETE FROM source_inventory_scans WHERE tracker_source_id=?",
                        (source_id,),
                    )
            elif case == "two-sources":
                tracker = await other.get_aggregate_tracker("history")
                tracker.sources.append(
                    TrackerSource(
                        source_key="right",
                        source_type="container",
                        source_rank=1,
                        source_config={
                            "image": "haproxy",
                            "registry": "registry.invalid",
                        },
                        release_channels=[
                            ReleaseChannel(
                                name="stable",
                                release_channel_key="right-stable",
                                type="release",
                            )
                        ],
                    )
                )
                tracker = await other.update_aggregate_tracker(tracker)
                right = next(s for s in tracker.sources if s.source_key == "right")
                releases = [
                    Release(
                        tracker_name="history",
                        tracker_type="container",
                        name=v,
                        tag_name=v,
                        version=v,
                        channel_name="stable",
                        commit_sha="sha256:" + c * 64,
                        url="",
                    )
                    for v, c in [("0.7", "d"), ("0.8", "e")]
                ]
                fetch = await other.create_source_fetch_run(
                    right.id, trigger_mode="manual"
                )
                await other.append_source_history_for_run(
                    fetch, right, releases, aggregate_tracker_id=tracker_id
                )
                await other.finalize_source_fetch_run(
                    fetch, status="success", fetched_count=2, filtered_in_count=2
                )
                for release in releases:
                    sid = await other.get_source_release_history_id(
                        right.id, release.commit_sha
                    )
                    await other.upsert_tracker_release_history(
                        tracker_id,
                        release,
                        primary_source_release_history_id=sid,
                        source_type="container",
                    )
            elif case == "latest-run":
                await db.execute(
                    "DELETE FROM source_inventory_scans WHERE tracker_source_id=?",
                    (source_id,),
                )
            else:
                # A recovery still needs 2.0 and its merge destination 1.0, not the quota winner 3.0.
                await db.execute(
                    "UPDATE tracker_release_history SET merged_into_tracker_release_history_id=(SELECT id FROM tracker_release_history WHERE version='1.0') WHERE version='2.0'"
                )
                await db.execute(
                    "INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) SELECT 'recover','fixture','fixture','fixture',json_object('tracker_release_history_id',id),'needs_attention',0,0,0,0 FROM tracker_release_history WHERE version='2.0'"
                )
            await db.commit()
            assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
            backup(path, directory / "releases.db")
            shutil.copyfile(system_secrets_path(), directory / "system-secrets.json")
            result = await other.cleanup_release_history(
                tracker_name="history", reclaim=False
            )
            queries = {
                "history": "SELECT id,version,merged_into_tracker_release_history_id FROM tracker_release_history ORDER BY id",
                "links": "SELECT tracker_release_history_id,source_release_history_id FROM tracker_release_history_sources ORDER BY 1,2",
                "tombstones": "SELECT identity_key,retention_count FROM tracker_release_history_tombstones ORDER BY 1",
                "source": "SELECT id,tag_name FROM source_release_history ORDER BY id",
                "aliases": "SELECT id,alias FROM source_release_aliases ORDER BY id",
                "alias_obs": "SELECT source_fetch_run_id,source_release_alias_id FROM source_release_alias_run_observations ORDER BY 1,2",
                "observations": "SELECT source_fetch_run_id,source_release_history_id FROM source_release_run_observations ORDER BY 1,2",
                "current": "SELECT tracker_release_history_id FROM tracker_current_releases ORDER BY 1",
                "fk": "PRAGMA foreign_key_check",
            }
            tables = {
                k: [list(row) for row in await (await db.execute(sql)).fetchall()]
                for k, sql in queries.items()
            }
            if case in ("stale-selection", "uninitialized-current"):
                assert [row[1] for row in tables["history"]] == ["1.0", "3.0"], (
                    case,
                    tables,
                )
            if case == "two-sources":
                assert [row[1] for row in tables["history"]] == ["3.0", "0.8"]
            if case != "parent-outside-quota":
                assert not tables["fk"]
            expected = dict(
                tables=tables,
                channels=[
                    [c["tracker_source_id"], c["channel_key"], c["retained_count"]]
                    for c in result["channels"]
                ],
                protected=result["protected_history_count"],
                deleted=result["tracker_release_history_deleted"],
                links=result["tracker_release_history_sources_deleted"],
                sources=result["source_release_history_deleted"],
                observations=result["source_release_run_observations_deleted"],
            )
            (directory / "expected.json").write_text(json.dumps(expected))
            summary[case] = expected
            if case == "parent-outside-quota":
                assert len(tables["fk"]) == 1 and tables["history"] == [
                    [2, "2.0", 1],
                    [3, "3.0", None],
                ]
                broken = directory / "broken"
                broken.mkdir()
                backup(path, broken / "releases.db")
                shutil.copyfile(system_secrets_path(), broken / "system-secrets.json")
                from releasetracker.services.database_orphans import prune_orphans
                from releasetracker.services.database_integrity import (
                    validate_relations,
                )
                from releasetracker.services.instance_backup import (
                    _create_archive,
                    restore_to_new_directory,
                )

                def probe(file):
                    with closing(
                        sqlite3.connect(file.as_uri() + "?mode=ro", uri=True)
                    ) as conn:
                        return dict(
                            violations=len(
                                conn.execute("PRAGMA foreign_key_check").fetchall()
                            ),
                            parent=conn.execute(
                                "SELECT merged_into_tracker_release_history_id FROM tracker_release_history WHERE id=2"
                            ).fetchone()[0],
                            recovery=conn.execute(
                                "SELECT state FROM tasks WHERE kind='recover' AND target_label='fixture'"
                            ).fetchone()[0],
                        )

                repaired = directory / "repaired"
                repaired.mkdir()
                backup(path, repaired / "releases.db")
                shutil.copyfile(system_secrets_path(), repaired / "system-secrets.json")
                with closing(sqlite3.connect(repaired / "releases.db")) as conn:
                    affected = prune_orphans(conn)
                    validate_relations(conn)
                    conn.commit()
                archive = _create_archive(
                    broken / "releases.db",
                    (broken / "system-secrets.json").read_bytes(),
                    directory / "archives",
                )
                restored = directory / "restored"
                manifest = await asyncio.to_thread(
                    restore_to_new_directory, archive, restored
                )
                summary[case]["recovery_paths"] = dict(
                    raw=probe(broken / "releases.db"),
                    offline=probe(repaired / "releases.db"),
                    restored=probe(restored / "releases.db"),
                    affected=affected,
                    archived=manifest["pruned_orphans"],
                )
                paths = summary[case]["recovery_paths"]
                assert paths["raw"] == dict(
                    violations=1, parent=1, recovery="needs_attention"
                )
                assert paths["offline"] == dict(
                    violations=0, parent=None, recovery="needs_attention"
                )
                assert paths["restored"] == dict(
                    violations=0, parent=None, recovery="cancelled"
                )
                assert affected and affected == manifest["pruned_orphans"]
                for source in (broken, repaired, restored):
                    frozen = directory / (source.name + "-frozen")
                    frozen.mkdir()
                    backup(source / "releases.db", frozen / "releases.db")
                    shutil.copyfile(
                        source / "system-secrets.json", frozen / "system-secrets.json"
                    )
        finally:
            await other.close()
    print(json.dumps(summary, sort_keys=True, indent=2))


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
        if "--quota" in sys.argv:
            await quota_cases(keys, tracker.id, src.id)
            return
        if "--protected" in sys.argv:
            await protection(store, db, tracker.id)
            return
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
        # Exercise the released lazy bootstrap on this already-pruned history; keep the exported DB unchanged.
        await db.execute("SAVEPOINT old_inventory")
        for table in (
            "tracker_channel_selections",
            "source_current_candidates",
            "source_inventory_scans",
        ):
            await db.execute(
                "DELETE FROM " + table + " WHERE tracker_source_id=?", (src.id,)
            )
        await selection.refresh_selections(store, tracker, commit=False)
        backfilled, known = await selection.bound_selection(store, src, "stable")
        assert (
            known
            and backfilled
            and backfilled.tag_name == bound.tag_name
            and backfilled.artifact_digest == latest["digest"]
        )
        tags = await (
            await db.execute(
                "SELECT tag_name FROM source_current_candidates WHERE tracker_source_id=? ORDER BY tag_name",
                (src.id,),
            )
        ).fetchall()
        assert [r[0] for r in tags] == kept
        await db.execute(
            "DELETE FROM source_release_alias_run_observations WHERE source_release_alias_id IN (SELECT id FROM source_release_aliases WHERE tracker_source_id=?)",
            (src.id,),
        )
        await db.execute(
            "DELETE FROM source_release_aliases WHERE tracker_source_id=?", (src.id,)
        )
        prior, known = await selection.bound_selection(store, src, "stable")
        assert known and prior and prior.tag_name == backfilled.tag_name
        await selection.refresh_selections(store, tracker, commit=False)
        after, known = await selection.bound_selection(store, src, "stable")
        assert known and after is None
        print(
            "released bootstrap after pointer removal: before refresh=%s, after refresh=None"
            % (prior.tag_name if prior else None),
            file=sys.stderr,
        )
        await db.execute("ROLLBACK TO old_inventory")
        await db.execute("RELEASE old_inventory")
        print(json.dumps(dict(summary=summary, cases=cases), sort_keys=True, indent=2))
    finally:
        await store.close()


asyncio.run(run())
