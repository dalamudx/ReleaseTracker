"""Call the 1.1.19 SSH proof collector with synthetic immutable image inspection records."""

import asyncio
import json
from types import SimpleNamespace
from releasetracker.services.deployment_version_evidence import (
    collect_ssh_version_evidence,
)


async def case(mode):
    a = "sha256:" + "a" * 64
    b = "sha256:" + "b" * 64
    digest = "sha256:" + "c" * 64
    selected = {"source_id": 10, "channel": "stable", "target": ["2", digest]}
    channel = {
        "name": "stable",
        "type": "release",
        "include_pattern": None,
        "exclude_pattern": None,
    }
    current = "nginx:1"
    target = "docker.io/library/nginx:2"
    running = [a, b]
    records = {
        k: {
            "Id": k,
            "RepoTags": [
                "index.docker.io/library/nginx:1",
                "nginx:1.0",
                "nginx:2",
                "nginx:2-rc1",
                "other:1",
            ],
            "RepoDigests": ["nginx@" + digest],
        }
        for k in running
    }
    if mode == "no-replicas":
        running = []
    if mode == "different-repo":
        target = "registry.example/team/nginx:2"
    if mode == "missing-inspect":
        records.pop(a)
    if mode == "wrong-id":
        records[a]["Id"] = b
    if mode == "mixed-digests":
        records[a]["RepoDigests"] = []
    if mode == "partial-alias":
        records[a]["RepoTags"] = ["registry-1.docker.io/library/nginx:1"]
    if mode == "after-pull":
        records[a]["RepoTags"].remove("nginx:2")
    if mode == "different-pull-tag":
        target = "nginx:1.0"
    if mode == "channel-rule":
        channel["exclude_pattern"] = "^1[.]"
    if mode == "invalid-id":
        running.append("not-an-image")
    if mode == "duplicate":
        running.append(a)
    if mode == "digest-reference":
        target = "docker.io/library/nginx@" + digest

    async def source(_):
        return SimpleNamespace(
            source_type="container",
            release_channels=[
                SimpleNamespace(name="stable", model_dump=lambda **_: channel)
            ],
        )

    async def inspect(identity):
        assert identity in (a, b)
        return records.get(identity)

    task = {
        "payload": {
            "targets": [selected],
            "policy_bindings": [
                {"service": "b", "tracker_source_id": 10, "channel_name": "stable"}
            ],
        }
    }
    proofs = await collect_ssh_version_evidence(
        SimpleNamespace(get_tracker_source=source),
        SimpleNamespace(target_ref={"mode": "ssh_compose"}),
        task,
        {"b": current},
        {"b": target},
        {"b": running},
        inspect,
    )
    assert len(proofs) == 1
    return dict(
        name=mode,
        selected=selected,
        channel=channel,
        current=current,
        target=target,
        running=running,
        records=records,
        want=proofs[0],
    )


async def main():
    print(
        json.dumps(
            [
                await case(m)
                for m in (
                    "normal",
                    "no-replicas",
                    "different-repo",
                    "missing-inspect",
                    "wrong-id",
                    "mixed-digests",
                    "partial-alias",
                    "after-pull",
                    "different-pull-tag",
                    "channel-rule",
                    "invalid-id",
                    "duplicate",
                    "digest-reference",
                )
            ]
        )
    )


asyncio.run(main())
