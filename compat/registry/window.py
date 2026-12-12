"""Record the released fetch_all loop. Only the registry and metadata I/O are replaced."""

import asyncio
import json
from datetime import datetime, timedelta
from unittest.mock import AsyncMock, patch

from releasetracker.trackers.docker import DockerTracker


def channel(name, pattern="", kind=None):
    return dict(name=name, include_pattern=pattern, type=kind, enabled=True)


async def run(
    name, tags, limit, *, channels=(), ages=None, prior=(), pointers=None, missing=()
):
    t = DockerTracker(
        "fixture", "org/demo", registry="registry.invalid", channels=list(channels)
    )
    times = {
        tag: (datetime(2026, 1, 1) + timedelta(seconds=n))
        for tag, n in (ages or {}).items()
    }
    pointers = pointers or {}
    t.configure_incremental_fetch(
        alias_last_observed=times, alias_digest_by_name=pointers, priority_aliases=prior
    )
    calls = []

    async def resolve(client, tag, bearer, scope):
        calls.append(tag)
        return (
            None if tag in missing else "sha256:" + "b" * 64,
            None,
            "missing" if tag in missing else None,
            bearer,
        )

    with (
        patch.object(t, "_get_bearer_token", AsyncMock(return_value=None)),
        patch.object(t, "_fetch_tags", AsyncMock(return_value=tags)),
        patch.object(t, "_resolve_manifest_digest", resolve),
        patch.object(t, "_enrich_registry_push_times", AsyncMock()),
    ):
        rows = await t.fetch_all(limit)
    assert (
        [r.tag_name for r in rows] == calls
        and len(calls) <= limit
        and list(t.last_complete_tags) == tags
    )
    return dict(
        name=name,
        tags=tags,
        limit=limit,
        channels=channels,
        observed={k: v.isoformat() for k, v in times.items()},
        priority=prior,
        pointers=[dict(tag=k, digest=v) for k, v in pointers.items()],
        missing=missing,
        probes=calls,
    )


async def scheduler_priority():
    from releasetracker.scheduler import ReleaseScheduler
    from releasetracker.storage.sqlite import SQLiteStorage
    from releasetracker.models import Release

    store = object.__new__(SQLiteStorage)
    sched = object.__new__(ReleaseScheduler)
    sched.storage = store
    results = []
    for name, version, sha, advance, reset in [
        ("startup", "1.2", "a", 0, True),
        ("failed", "1.2", "a", 0, False),
        ("observed", "1.2", "a", 1, False),
        ("republished", "1.2", "b", 1, False),
        ("restart", "1.2", "b", 2, True),
        ("new-winner", "2.0", "c", 2, False),
    ]:
        if reset:
            sched._container_selection_probe_state = {}
            sched._container_selection_probe_observed = {}
        observed = {
            tag: datetime(2026, 1, 1) + timedelta(seconds=advance)
            for tag in ["latest", "1.2", "2.0"]
        }
        store.get_source_alias_last_observed = AsyncMock(return_value=observed)
        store.get_source_alias_latest_digests = AsyncMock(return_value={})
        t = DockerTracker(
            "fixture",
            "org/demo",
            registry="registry.invalid",
            channels=[channel("stable", r"^latest$"), channel("beta", r"^\d+\.")],
        )
        digest = "sha256:" + sha * 64
        h = Release(
            tracker_name="fixture",
            tracker_type="container",
            version=version,
            tag_name=version,
            name=version,
            url="",
            commit_sha=digest,
            artifact_digest=digest,
        )
        await sched._configure_container_tracker_fetch_state(
            71, t, [h], priority_aliases=("event",)
        )
        results.append(
            dict(
                label=name,
                version=version,
                digest=digest,
                observed={k: v.isoformat() for k, v in observed.items()},
                reset=reset,
                priority=t._priority_aliases,
            )
        )
    return results


async def main():
    tags = [
        "edge",
        "v2.0",
        "latest",
        "1.0",
        "stable",
        "v2.0.0",
        "10.2",
        "3.0-rc1",
        "1.0-abcdef0",
        "build-2",
        "build-12",
        "main",
        "nightly",
        "beta",
    ]
    observed = {k: len(tags) - i for i, k in enumerate(tags)}
    old = "sha256:" + "a" * 64
    cases = [
        await run("empty", [], 2),
        await run("first", tags, 5),
        await run("ties-natural", tags, 30),
        await run("event-after-winner", tags, 2, prior=["absent", "1.0", "1.0"]),
        await run("all-seen", tags, 8, ages=observed),
        await run(
            "unseen-and-floating",
            tags,
            5,
            ages={k: v for k, v in observed.items() if k != "1.0"},
        ),
        await run(
            "rotating-winners",
            tags,
            2,
            ages=observed,
            channels=[
                channel("beta", r"^1\."),
                channel("canary", r"^v2\."),
                channel("stable", r"^stable$"),
            ],
        ),
        await run(
            "types",
            tags,
            3,
            channels=[
                channel("prerelease", "", "prerelease"),
                channel("stable", "", "release"),
            ],
        ),
        await run(
            "moved-siblings",
            tags,
            3,
            prior=["10.2"],
            pointers={k: old for k in ["10.2", "stable", "latest", "removed"]},
        ),
        await run("missing-manifest", tags, 2, prior=["10.2"], missing=["10.2"]),
        await run("no-match", tags, 2, channels=[channel("stable", r"^unknown$")]),
        await run(
            "only-immutable",
            ["1.0-deadbee", "2.0-aabbccd", "build-9", "build-10"],
            3,
            ages={"1.0-deadbee": 1, "build-10": 2},
        ),
    ]
    print(
        json.dumps(dict(windows=cases, priority=await scheduler_priority()), indent=2)
    )


asyncio.run(main())
