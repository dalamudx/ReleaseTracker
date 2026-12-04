"""Record the history decisions of the released scheduler, with only upstream I/O stubbed."""

import asyncio
from contextlib import closing
from datetime import datetime, timezone
import json
from pathlib import Path
import sqlite3
import shutil
import subprocess
from unittest.mock import patch

from releasetracker.models import AggregateTracker, Credential, Release, TrackerSource
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
from releasetracker.storage import sqlite_selection
from releasetracker.scheduler import ReleaseScheduler
from releasetracker.trackers.base import BaseTracker


class Clock(datetime):
    @classmethod
    def now(cls, tz=None):
        return cls(2026, 1, 3, 4, 5, 6, 678901, tzinfo=tz)


class Fixture(BaseTracker):
    def __init__(self, kind, key, sha):
        super().__init__("history", channels=[])
        self.rows = [
            Release(
                tracker_name="history",
                tracker_type=kind,
                tag_name="v1.2.3" if kind != "container" else "1.2.3",
                version="1.2.3",
                name=key,
                url="",
                published_at=datetime(2026, 1, 1, tzinfo=timezone.utc),
                body=key,
                commit_sha=sha,
            )
        ]

    async def fetch_all(self, limit=10, fallback_tags=False):
        return self.rows

    async def fetch_latest(self, fallback_tags=False):
        return self.rows[0]


async def run():
    path = database_path()
    root = Path("/replay")
    assert not path.exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        capture_output=True,
        check=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(path), keys)
    try:
        await store.initialize()
        await store.create_credential(
            Credential(name="proof", type="github", token="synthetic-fixture")
        )
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="history",
                primary_changelog_source_key="left",
                sources=[
                    TrackerSource(
                        source_key=k, source_type=kind, source_rank=i, source_config=cfg
                    )
                    for i, (k, kind, cfg) in enumerate(
                        [
                            ("left", "github", {"repo": "org/left"}),
                            ("right", "github", {"repo": "org/right"}),
                            (
                                "image",
                                "container",
                                {"image": "demo/nginx", "registry": "example.invalid"},
                            ),
                        ]
                    )
                ],
            )
        )
        db = await store._get_connection()
        sched = ReleaseScheduler(store)
        a = "sha256:" + "a" * 64
        b = "sha256:" + "b" * 64
        sha = a

        async def upstream(cfg):
            key = cfg.repo if cfg.type == "github" else "image"
            if key.startswith("org/partial-"):
                if phase == "partial-failure" and key.endswith("right"):
                    raise RuntimeError("synthetic upstream unavailable")
                v = "1.0" if phase in {"partial-baseline", "third-only"} else "2.0"
                f = Fixture("github", key, key + v)
                f.rows[0] = f.rows[0].model_copy(
                    update={
                        "tag_name": v,
                        "version": v,
                        "published_at": datetime(
                            2026, 1, int(v[0]), tzinfo=timezone.utc
                        ),
                    }
                )
                return f
            return Fixture(
                cfg.type,
                key,
                sha if key == "image" else "a1" if key == "org/left" else "b2",
            )

        sched._create_tracker = upstream
        steps = []
        checks = []
        written = {}
        append = store.append_source_history_for_run

        async def capture_append(run, source, items, **kw):
            result = await append(run, source, items, **kw)
            written[run] = result.copy()
            return result

        store.append_source_history_for_run = capture_append
        phase = ""
        upsert = store.upsert_tracker_release_history
        merge = store.merge_tracker_release_history_sources

        async def record(kind, args, call=None, *, selected=tracker.id):
            i = len(steps)
            steps.append(
                None
            )  # Reserve the parent operation while a nested rebuild is recorded.
            directory = root / str(i)
            directory.mkdir()
            shutil.copyfile(system_secrets_path(), directory / "system-secrets.json")
            # Unlike a second connection's online backup, serialization includes pending observations.
            previous = []
            if kind == "projection":
                previous = [
                    dict(r)
                    for r in await (
                        await db.execute(
                            "SELECT * FROM tracker_channel_selections ORDER BY 1,2"
                        )
                    ).fetchall()
                ]
                for row in previous:
                    if row["release_payload"] is not None:
                        row["release_payload"] = json.loads(row["release_payload"])
            image = await db._execute(lambda: db._conn.serialize())
            (directory / "releases.db").write_bytes(image)
            with (
                patch("releasetracker.storage.sqlite.datetime", Clock),
                patch("releasetracker.storage.sqlite_current_releases.datetime", Clock),
                patch("releasetracker.storage.sqlite_selection.datetime", Clock),
                patch("releasetracker.storage.sqlite_release_history.datetime", Clock),
            ):
                result = await call() if call is not None else None
            tables = {
                t: [
                    dict(r)
                    for r in await (
                        await db.execute("SELECT * FROM " + t + " ORDER BY 1,2")
                    ).fetchall()
                ]
                for t in (
                    (
                        "source_release_observations",
                        "canonical_releases",
                        "canonical_release_observations",
                    )
                    if kind == "observations"
                    else ("canonical_releases", "canonical_release_observations")
                    if kind == "rebuild"
                    else ("tracker_current_releases", "tracker_channel_selections")
                    if kind in {"projection", "partial-state"}
                    else ("tracker_release_history", "tracker_release_history_sources")
                )
            }
            for row in tables.get("source_release_observations", []):
                row["raw_payload"] = json.loads(row["raw_payload"])
            for row in tables.get("tracker_channel_selections", []):
                if row["release_payload"] is not None:
                    row["release_payload"] = json.loads(row["release_payload"])
            steps[i] = dict(
                phase=phase,
                kind=kind,
                args=args,
                result=None if kind == "projection" else result,
                tracker=selected,
                correlated=[
                    # A fresh Release model stamps created_at on every read, not an upstream observation.
                    c
                    | {
                        "release": c["release"].model_dump(
                            mode="json", exclude={"created_at"}
                        )
                    }
                    for c in await store.get_correlated_release_candidates(selected)
                ],
                tables=tables,
                previous=previous,
                stamp=Clock.now().isoformat(),
            )
            return result

        async def observe_upsert(parent, release, **kw):
            return await record(
                "upsert",
                dict(parent=parent, item=release.model_dump(mode="json"), **kw),
                lambda: upsert(parent, release, **kw),
            )

        async def observe_merge(**kw):
            return await record("merge", kw, lambda: merge(**kw))

        store.upsert_tracker_release_history = observe_upsert
        store.merge_tracker_release_history_sources = observe_merge
        rebuild = store._rebuild_canonical_releases_for_tracker

        async def observe_rebuild(conn, parent):
            return await record(
                "rebuild", {}, lambda: rebuild(conn, parent), selected=parent
            )

        store._rebuild_canonical_releases_for_tracker = observe_rebuild
        save = store.save_source_observations

        async def observe_source(
            parent, source, items, *, observed_at=None, append_truth=True
        ):
            if append_truth:
                return await save(
                    parent, source, items, observed_at=observed_at, append_truth=True
                )
            when = observed_at or Clock.now()
            return await record(
                "observations",
                dict(
                    source=source.id,
                    observed=when.isoformat(),
                    items=[c.model_dump(mode="json") for c in items],
                ),
                lambda: save(
                    parent, source, items, observed_at=when, append_truth=False
                ),
                selected=parent,
            )

        store.save_source_observations = observe_source

        def attach_runs(name, res):
            for step in steps:
                if step["phase"] == name and step["kind"] == "projection":
                    step["args"]["runs"] = res["source_fetch_run_ids"]
            batch = [(i, s) for i, s in enumerate(steps) if s["phase"] == name]
            ops = [(i, s) for i, s in batch if s["kind"] in {"upsert", "merge"}]
            assert ops, name
            first, begin = ops[0]
            _, end = ops[-1]
            shutil.copytree(root / str(first), root / ("check-" + name))
            obs = {
                s["args"]["source"]: s["args"]["items"]
                for _, s in batch
                if s["kind"] == "observations"
            }
            checks.append(
                dict(
                    phase=name,
                    tracker=begin["args"].get("parent")
                    or begin["args"]["aggregate_tracker_id"],
                    stamp=begin["stamp"],
                    sources=[
                        dict(
                            source=s,
                            run=r,
                            items=obs.get(s),
                            written=written.get(r, {}),
                        )
                        for s, r in res["source_fetch_run_ids"].items()
                    ],
                    tables=end["tables"],
                )
            )

        publish = sched._refresh_tracker_projection_and_notify

        async def observe_projection(**kw):
            return await record(
                "projection",
                {},
                lambda: publish(**kw),
                selected=kw["aggregate_tracker_id"],
            )

        sched._refresh_tracker_projection_and_notify = observe_projection
        # Exercise the digest and tag-key lookups against newer unrelated rows with identical keys.
        selected = None
        for name in ("read-selected", "read-unrelated"):
            fixtures = await store.create_aggregate_tracker(
                AggregateTracker(
                    name=name,
                    sources=[
                        TrackerSource(
                            source_key=k,
                            source_type="container",
                            source_rank=i,
                            source_config={
                                "image": f"example/{k}",
                                "registry": "example.invalid",
                            },
                        )
                        for i, k in enumerate(("first", "second"))
                    ]
                    + [
                        TrackerSource(
                            source_key="repo",
                            source_rank=2,
                            source_type="github",
                            source_config={"repo": "org/example"},
                        )
                    ],
                )
            )
            first = fixtures.sources[0]
            if selected is None:
                selected = fixtures
            for digest in (a, b):
                release = Fixture("container", "same-tag", digest).rows[0]
                await store.save_source_observations(
                    fixtures.id, first, [release], observed_at=Clock.now(timezone.utc)
                )
        first, second, repo = selected.sources
        for phase, observed, expected in [
            ("exact-older", a, a),
            ("tag-fallback", None, b),
            ("conflicting-digests", b, None),
            ("git-with-conflicting-digests", b, None),
        ]:
            if phase == "git-with-conflicting-digests":
                await store.save_source_observations(
                    selected.id,
                    repo,
                    Fixture("github", "org/example", "git").rows,
                    observed_at=Clock.now(timezone.utc),
                )
            if phase == "conflicting-digests":
                await store.save_source_observations(
                    selected.id,
                    second,
                    Fixture("container", "same-tag", a).rows,
                    observed_at=Clock.now(timezone.utc),
                )
            await store.save_source_observations(
                selected.id,
                first,
                Fixture("container", "same-tag", observed).rows,
                observed_at=Clock.now(timezone.utc),
                append_truth=False,
            )
            await record("correlations", {}, selected=selected.id)
            items = steps[-1]["correlated"]
            if phase == "conflicting-digests":
                assert {
                    (tuple(r["tracker_source_ids"]), r["release"]["artifact_digest"])
                    for r in items
                } == {((first.id,), b), ((second.id,), a)}
            else:
                (item,) = items
                assert item["release"]["artifact_digest"] == expected and set(
                    item["tracker_source_ids"]
                ) == (
                    {first.id, second.id, repo.id}
                    if phase == "git-with-conflicting-digests"
                    else {first.id}
                )
        partial = await store.create_aggregate_tracker(
            AggregateTracker(
                name="partial",
                sources=[
                    TrackerSource(
                        source_key=k,
                        source_type="github",
                        source_rank=i,
                        source_config={"repo": "org/partial-" + k},
                    )
                    for i, k in enumerate(("left", "right", "third"))
                ],
            )
        )
        partial_evidence = {}
        for phase, requested in [
            ("partial-baseline", {"left", "right", "third"}),
            ("partial-failure", {"left", "right"}),
            ("third-only", {"third"}),
            ("left-only", {"left"}),
            ("partial-retry", {"left", "right", "third"}),
        ]:
            count = len([s for s in steps if s["kind"] == "projection"])
            res = await sched._process_aggregate_tracker_check(
                "partial",
                partial,
                None,
                source_ids={s.id for s in partial.sources if s.source_key in requested},
                trigger_mode="manual",
                queued_check=True,
            )
            attach_runs(phase, res)
            projected = [
                r[0]
                for r in await (
                    await db.execute(
                        "SELECT version FROM tracker_current_releases WHERE aggregate_tracker_id=? ORDER BY id",
                        (partial.id,),
                    )
                ).fetchall()
            ]
            bound = {}
            for source in partial.sources:
                dest, initialized = await sqlite_selection.bound_selection(
                    store, source, "stable"
                )
                assert initialized
                bound[source.id] = dest.version if dest else None
            failed = phase == "partial-failure"
            expect = (
                "2.0"
                if phase in {"partial-retry", "third-only", "left-only"}
                else "1.0"
            )
            assert (
                bool(res["source_failures"]) == failed
                and res["latest_version"] == expect
                and projected == [expect]
            ), (phase, res["latest_version"], projected, bound)
            assert len([s for s in steps if s["kind"] == "projection"]) == count + int(
                not failed
            )
            assert [bound[s.id] for s in partial.sources] == (
                [None, "1.0", "1.0"]
                if failed
                else ["2.0", "1.0", "1.0"]
                if phase in {"third-only", "left-only"}
                else [expect] * 3
            ), (phase, bound)
            await record(
                "partial-state",
                dict(bound=bound, runs=res["source_fetch_run_ids"]),
                selected=partial.id,
            )
            partial_evidence[phase] = dict(
                checked=sorted(
                    s.source_key
                    for s in partial.sources
                    if s.id in res["source_fetch_run_ids"]
                ),
                projected=projected,
                bound={s.source_key: bound[s.id] for s in partial.sources},
                failures=len(res["source_failures"]),
            )

        summary = []
        for phase, active in [
            ("image-alone", {"image"}),
            ("right-arrives", {"right", "image"}),
            ("left-arrives", {"left", "right", "image"}),
            ("repeat", {"left", "right", "image"}),
            ("new-image", {"left", "right", "image"}),
            ("primary-change", {"left", "right", "image"}),
        ]:
            if phase == "new-image":
                sha = b
            if phase == "primary-change":
                tracker = await store.update_aggregate_tracker(
                    tracker.model_copy(
                        update={
                            "primary_changelog_source_key": "right",
                            "sources": [
                                s.model_copy(
                                    update={
                                        "source_rank": 0
                                        if s.source_key == "right"
                                        else 1
                                        if s.source_key == "left"
                                        else 2
                                    }
                                )
                                for s in tracker.sources
                            ],
                        }
                    )
                )
            status = await sched._process_aggregate_tracker_check(
                "history",
                tracker,
                None,
                source_ids={s.id for s in tracker.sources if s.source_key in active},
                trigger_mode="manual",
                queued_check=True,
            )
            attach_runs(phase, status)
            if phase == "right-arrives":
                # A recovery that needs operator attention pins the actual right-hand record across the handoff.
                cursor = await db.execute(
                    "INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) SELECT 'recover','fixture','fixture','fixture',json_object('tracker_release_history_id',id),'needs_attention',0,0,0,0 FROM tracker_release_history WHERE identity_key='b2'"
                )
                assert cursor.rowcount == 1
                await db.commit()
            edges = [
                list(r)
                for r in await (
                    await db.execute(
                        "SELECT id,identity_key,merged_into_tracker_release_history_id FROM tracker_release_history ORDER BY id"
                    )
                ).fetchall()
            ]
            visible = [
                r.version
                for r in await store.get_tracker_release_history_releases(tracker.id)
            ]
            summary.append(
                dict(
                    phase=phase,
                    history=edges,
                    visible=visible,
                    latest=status.get("latest_version"),
                    failures=status.get("source_failures"),
                )
            )
            assert status["latest_version"] == "1.2.3" and not status["source_failures"]
            assert len(visible) == (2 if phase == "new-image" else 1)
            assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
        assert any(s["kind"] == "merge" for s in steps) and all(
            any(s["phase"] == item["phase"] for s in steps) for item in summary
        )
        from releasetracker.services.database_orphans import prune_orphans
        from releasetracker.services.database_integrity import validate_relations
        from releasetracker.services.instance_backup import (
            _create_archive,
            restore_to_new_directory,
        )

        def cycle_state(file):
            with closing(sqlite3.connect(file.as_uri() + "?mode=ro", uri=True)) as conn:
                cycle = conn.execute(
                    "SELECT a.identity_key,b.identity_key FROM tracker_release_history a JOIN tracker_release_history b ON b.id=a.merged_into_tracker_release_history_id AND b.merged_into_tracker_release_history_id=a.id ORDER BY 1"
                ).fetchall()
                return dict(
                    cycle=cycle,
                    intent=conn.execute(
                        "SELECT state FROM tasks WHERE target_label='fixture'"
                    ).fetchone()[0],
                    fk=conn.execute("PRAGMA foreign_key_check").fetchall(),
                )

        with closing(sqlite3.connect(path)) as conn:
            # 1.1.19 checks FK and task relationships, not whether merge chains end.
            validate_relations(conn)
            assert not prune_orphans(conn)
        archive = _create_archive(
            path, system_secrets_path().read_bytes(), root / "archives"
        )
        restored = root / "restored"
        manifest = await asyncio.to_thread(restore_to_new_directory, archive, restored)
        assert not manifest.get("pruned_orphans")
        states = {
            "released": cycle_state(path),
            "restored": cycle_state(restored / "releases.db"),
        }
        assert states["released"] == dict(
            cycle=[("a1", "b2"), ("b2", "a1")], intent="needs_attention", fk=[]
        ) and states["restored"] == dict(
            cycle=states["released"]["cycle"], intent="cancelled", fk=[]
        )
        summary[-1]["recovery_paths"] = states
        summary[-1]["partial_retry"] = partial_evidence
        for file, name in (
            (path, "cycle"),
            (restored / "releases.db", "restored-cycle"),
        ):
            folder = root / name
            folder.mkdir()
            shutil.copyfile(system_secrets_path(), folder / "system-secrets.json")
            with (
                closing(sqlite3.connect(file)) as r,
                closing(sqlite3.connect(folder / "releases.db")) as w,
            ):
                r.backup(w)
        (root / "steps.json").write_text(json.dumps(steps))
        (root / "checks.json").write_text(json.dumps(checks))
        summary[-1]["operations"] = {
            k: sum(s["kind"] == k for s in steps)
            for k in sorted({s["kind"] for s in steps})
        }
        assert summary[-1]["operations"]["rebuild"] >= 6
        assert (
            summary[-1]["operations"]["observations"] >= 19
            and summary[-1]["operations"]["projection"] == 10
        )
        print(json.dumps(summary, indent=2))
    finally:
        await store.close()


if __name__ == "__main__":
    asyncio.run(run())
