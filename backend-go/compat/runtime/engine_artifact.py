"""Released container and native Compose alias proofs; local inspect only."""
import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock

from releasetracker.services.deployment_version_evidence import collect_version_evidence


async def main():
    a, b, digest = ("sha256:" + c * 64 for c in "abc")
    selected = {"source_id": 1, "channel": "stable", "target": ["2", digest]}
    channel = {"name": "stable", "type": "release", "exclude_pattern": "^9"}
    source = SimpleNamespace(source_type="container", release_channels=[SimpleNamespace(name="stable", model_dump=lambda **_: channel)])
    storage = SimpleNamespace(get_tracker_source=AsyncMock(return_value=source))
    task = {"payload": {"targets": [selected], "policy_bindings": [{"service": "api", "tracker_source_id": 1, "channel_name": "stable"}]}}
    rows = []
    for mode in ("container", "docker_compose"):
        for case in ("same", "alias-moved", "alias-missing", "member-missing", "digest-missing", "foreign-repo", "distinct-ids", "duplicate-member"):
            service = None if mode == "container" else "api"
            running = [a]
            if case in ("distinct-ids", "duplicate-member"):
                if service is None:
                    continue
                running.append(b if case == "distinct-ids" else a)
            current, target = "nginx:1", "docker.io/library/nginx:2"
            records = {i: {"Id": i, "RepoTags": ["nginx:2", "nginx:9", "nginx:1"] if i == a else ["nginx:2"], "RepoDigests": ["nginx@" + digest]} for i in running}
            target_id = a
            if case == "alias-moved":
                target_id = b
            if case == "alias-missing":
                target_id = ""
            if case == "member-missing":
                records.pop(a)
            if case == "digest-missing":
                records[a]["RepoDigests"] = []
            if case == "foreign-repo":
                target = "other.example/team/nginx:2"
            def inspect(_, ref):
                return ({"Id": target_id} if ref == target and target_id else records.get(ref))
            members = [{"compose_service": service, "recovery_evidence": {"image_id": i}} for i in running]
            snapshot = {"mode": mode, "snapshots": members} if service else members[0]
            adapter = SimpleNamespace(inspect_local_image=AsyncMock(side_effect=inspect))
            executor = SimpleNamespace(target_ref={"mode": mode})
            proof, = await collect_version_evidence(storage, adapter, executor, task, snapshot, {service: current}, {service: target})
            rows.append(dict(name=f"{mode}/{case}", selected=selected, channel=channel, current=current, target=target, running=running, records=records, service=service, target_id=target_id, want=proof))
    print(json.dumps(rows))


asyncio.run(main())
