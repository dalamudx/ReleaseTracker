"""Record each 1.1.19 source-history transaction, independently of the Go writer."""

import asyncio
from contextlib import closing
from datetime import datetime, timedelta
import json
from pathlib import Path
import shutil
import sqlite3
import subprocess

from releasetracker.models import AggregateTracker, Credential, Release, TrackerSource
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage import sqlite_selection
from releasetracker.storage.sqlite import SQLiteStorage

TABLES = (
    "source_release_history",
    "source_release_aliases",
    "source_release_run_observations",
    "source_release_alias_run_observations",
)


async def record_bootstrap(root, store, tracker):
    db = await store._get_connection()
    source = next(s for s in tracker.sources if s.source_type == "container")
    # A valid pre-inventory installation can also have observations but no audit rows.
    extra = await store.create_aggregate_tracker(
        AggregateTracker(
            name="observation-only",
            sources=[
                TrackerSource(
                    source_key="image",
                    source_type="container",
                    source_config={"image": "nginx", "registry": "registry.invalid"},
                ),
                TrackerSource(
                    source_key="empty",
                    source_type="github",
                    source_config={"repo": "org/empty"},
                ),
            ],
        )
    )
    await db.execute(
        "INSERT INTO source_release_observations(tracker_source_id,source_release_key,name,tag_name,version,url,prerelease,commit_sha,observed_at,created_at,updated_at) VALUES(?,'9.0','9.0','9.0','9.0','',0,?,'2026-01-01','2026-01-01','2026-01-01')",
        (extra.sources[0].id, "sha256:" + "9" * 64),
    )
    for table in (
        "tracker_channel_selections",
        "source_inventory_scans",
        "source_current_candidates",
    ):
        await db.execute("DELETE FROM " + table)
    await db.commit()
    out = root / "bootstrap"
    out.mkdir()
    shutil.copyfile(system_secrets_path(), out / "system-secrets.json")
    await db.execute("VACUUM INTO ?", (str(out / "releases.db"),))
    phases = []
    for phase in ("initial", "recheck"):
        if phase == "recheck":
            # Remove all pointer evidence from the bootstrap container, without a new upstream scan.
            await db.execute(
                "DELETE FROM source_release_alias_run_observations WHERE source_release_alias_id IN (SELECT id FROM source_release_aliases WHERE tracker_source_id=?)",
                (source.id,),
            )
            await db.execute(
                "DELETE FROM source_release_aliases WHERE tracker_source_id=?",
                (source.id,),
            )
        result = []
        for tr in (tracker, extra):
            await sqlite_selection.refresh_selections(store, tr)
            for s in tr.sources:
                candidates = []
                for tag, listed, confirmed, payload in await (
                    await db.execute(
                        "SELECT tag_name,listed,confirmed,payload FROM source_current_candidates WHERE tracker_source_id=? ORDER BY tag_name",
                        (s.id,),
                    )
                ).fetchall():
                    p = json.loads(payload)
                    candidates.append(
                        dict(
                            tag=tag,
                            listed=bool(listed),
                            confirmed=bool(confirmed),
                            **{
                                k: p.get(k)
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
                        )
                    )
                row = await (
                    await db.execute(
                        "SELECT state,reason,revision,release_payload FROM tracker_channel_selections WHERE tracker_source_id=?",
                        (s.id,),
                    )
                ).fetchone()
                p = json.loads(row[3]) if row[3] else {}
                target, handled = await sqlite_selection.bound_selection(
                    store, s, "stable"
                )
                assert handled
                result.append(
                    dict(
                        source=s.id,
                        kind=s.source_type,
                        inventory=candidates,
                        state=row[0],
                        reason=row[1],
                        revision=row[2],
                        shown=p.get("tag_name"),
                        bound=target.artifact_digest if target else None,
                    )
                )
        phases.append(result)
    (root / "bootstrap.json").write_text(
        json.dumps({"container": source.id, "phases": phases})
    )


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
        db = await store._get_connection()
        tracker = await store.create_aggregate_tracker(
            AggregateTracker(
                name="history",
                sources=[
                    TrackerSource(source_key=kind, source_type=kind, source_config=cfg)
                    for kind, cfg in [
                        ("github", {"repo": "org/demo"}),
                        ("gitlab", {"project": "org/demo"}),
                        ("gitea", {"repo": "org/demo"}),
                        (
                            "container",
                            {"image": "nginx", "registry": "registry.invalid"},
                        ),
                        ("helm", {"repo": "https://chart.invalid", "chart": "demo"}),
                    ]
                ],
            )
        )
        sources = {s.source_key: s for s in tracker.sources}
        first = "2026-01-03T01:02:03+02:00"
        later = "2026-02-04T05:06:07.120000+00:00"
        a = "sha256:" + "a" * 64
        b = "sha256:" + "b" * 64

        def item(tag, sha=None, **kw):
            return dict(
                tag_name=tag,
                version=tag,
                commit_sha=sha,
                name="Fixture " + tag,
                url="",
                **kw,
            )

        cases = [
            (
                "git-first",
                "github",
                [
                    item(
                        "v1.0",
                        "AbC",
                        body="first",
                        published_at=first,
                        channel_name="stable",
                    )
                ],
            ),
            (
                "git-repeat",
                "github",
                [
                    item(
                        "v1.0",
                        "AbC",
                        body="changed",
                        published_at=later,
                        changelog_url="https://example.invalid/notes",
                    )
                ],
            ),
            (
                "git-alias",
                "github",
                [item("release/1.0", "AbC", body=None, channel_name="rc")],
            ),
            ("git-republish", "github", [item("v1.0", "DEF", published_at=later)]),
            ("gitlab-same-identity", "gitlab", [item("v1.0", "AbC")]),
            (
                "gitea-no-sha",
                "gitea",
                [item("v2.0", published_at=first), item("v2.0", published_at=later)],
            ),
            (
                "chart-without-digest",
                "helm",
                [item("other", app_version="2", chart_version="3.1")],
            ),
            (
                "chart-with-digest",
                "helm",
                [item("other", a, app_version="2", chart_version="3.1")],
            ),
            (
                "image-aliases",
                "container",
                [
                    item("2.0.3", a, registry_pushed_at=first, oci_version="2.0.3"),
                    item("latest", a),
                ],
            ),
            (
                "lower-display-enrichment",
                "container",
                [
                    item(
                        "latest",
                        a,
                        artifact_created_at=first,
                        registry_modified_at=later,
                        oci_revision="ABC",
                    )
                ],
            ),
            (
                "same-image",
                "container",
                [item("2.0.3", a, artifact_created_at=later, source_created_at=later)],
            ),
            ("missing-manifest", "container", [item("2.0.3")]),
            ("changed-manifest", "container", [item("2.0.3", b)]),
            ("unknown-tag", "container", [item("new")]),
            ("tombstoned", "github", [item("old", "DEAD")]),
            ("raised-quota", "github", [item("old", "DEAD")]),
        ]
        await db.execute(
            "INSERT INTO tracker_release_history_tombstones(aggregate_tracker_id,identity_key,retention_count,pruned_at) VALUES(?,?,20,?)",
            (tracker.id, "dead", first),
        )
        await db.commit()
        pending = []
        for i, (label, kind, items) in enumerate(cases):
            stamp = datetime(2026, 1, 1, 0, 0, 0, 120000) + timedelta(minutes=i)
            source = sources[kind]
            rid = await store.create_source_fetch_run(
                source.id, trigger_mode="manual", started_at=stamp
            )
            pending.append((label, source, items, stamp, rid))
        with (
            closing(sqlite3.connect(path)) as src,
            closing(sqlite3.connect(root / "releases.db")) as dst,
        ):
            src.backup(dst)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        steps = []
        for label, src, items, stamp, rid in pending:
            quota = 21 if label == "raised-quota" else 20
            await store.set_setting(
                "system.release_history_retention_count", str(quota)
            )
            rows = [
                Release(tracker_name=tracker.name, tracker_type=src.source_type, **item)
                for item in items
            ]
            ids = await store.append_source_history_for_run(
                rid, src, rows, aggregate_tracker_id=tracker.id, observed_at=stamp
            )
            tables = {}
            for table in TABLES:
                records = [
                    dict(r)
                    for r in await (
                        await db.execute("SELECT * FROM " + table + " ORDER BY 1,2")
                    ).fetchall()
                ]
                tables[table] = records
                for record in records:
                    if "raw_payload" in record:
                        record["raw_payload"] = json.loads(record["raw_payload"])
            assert not await (await db.execute("PRAGMA foreign_key_check")).fetchall()
            steps.append(
                dict(
                    name=label,
                    quota=quota,
                    source=src.id,
                    run=rid,
                    stamp=stamp.isoformat(),
                    items=[r.model_dump(mode="json") for r in rows],
                    ids=ids,
                    tables=tables,
                )
            )
        assert steps[-2]["ids"] == {} and steps[-1]["ids"]
        (root / "steps.json").write_text(json.dumps(steps))
        await record_bootstrap(root, store, tracker)
        print(f"{len(steps)} released source history transactions")
    finally:
        await store.close()


if __name__ == "__main__":
    asyncio.run(run())
