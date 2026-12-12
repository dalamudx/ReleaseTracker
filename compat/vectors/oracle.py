"""Golden values from published Python code; release only synthetic inputs/outputs."""

import asyncio
import hashlib
import json
import re
from dataclasses import asdict
from types import SimpleNamespace as NS
from unittest.mock import AsyncMock, patch

from releasetracker import __version__, executor_trigger as trigger
from releasetracker.services import deployment_plan as plan
from releasetracker.tag_ordering import compile_pattern, tag_order
from releasetracker.versioning import parsed_version


def canonical(row):
    return json.dumps(row, sort_keys=True, separators=(",", ":"), allow_nan=False)


def preimage(raw, digest):
    assert hashlib.sha256(raw.encode()).hexdigest() == digest
    return {"canonical_utf8": raw, "sha256": digest}


def versions():
    cases = [
        ("v1.2.9", "release/1.2.10"),
        ("1.2.3+build.1", "1.2.3+build.9"),
        ("1.0.0-rc.2", "1.0.0-rc.10"),
        ("2.0.0rc1", "2.0.0"),
        ("1.0.post1", "1.0"),
        ("v2", "2.0.0"),
        ("latest", "1"),
        (None, ""),
        ("1.0.0-01", "1.0.0"),
    ]
    out = []
    for left, right in cases:
        a, b = parsed_version(left), parsed_version(right)
        result = None if a is None or b is None else (a > b) - (a < b)
        out.append({"left": left, "right": right, "comparison": result})
    return out


def patterns():
    out = []
    for pattern, tags in [
        (
            r"构建-(?<version>\d+)-r(?<revision>\d+)",
            ["构建-12-r10", "构建-1-r2", "构建-1"],
        ),
        (r"^v\d{1,3}$", ["v2", "v1234"]),
        ("a{300}", ["a"]),
        ("", [""]),
        (r"(a)\1", ["aa"]),
        ("[", ["x"]),
    ]:
        for tag in tags:
            case = {"pattern": pattern, "tag": tag}
            try:
                compiled = compile_pattern(pattern)
                order = tag_order(tag, {"include_pattern": pattern})
                case.update(
                    accepted=True,
                    matches=compiled.fullmatch(tag) is not None,
                    order=asdict(order) if order else None,
                )
            except re.error as exc:
                case.update(accepted=False, error=exc.msg)
            out.append(case)
    return out


async def revision():
    # Mock selection IO, not target projection, ordering, identity, or enqueue logic.
    bindings = [
        {"service": "网关", "tracker_source_id": 7, "channel_name": "稳定"},
        {"service": "api", "tracker_source_id": 4, "channel_name": "stable"},
    ]
    cfg = NS(
        id=31,
        enabled=True,
        update_mode="auto",
        service_bindings=[NS(**b) for b in bindings],
        target_ref={"mode": "kubernetes_workload"},
    )
    db = AsyncMock()
    db.get_executor_binding.side_effect = lambda n: (
        NS(name="应用"),
        NS(enabled=True, source_type="helm" if n == 7 else "docker"),
    )
    db.get_executor_desired_state.return_value = None

    def select(*args, tracker_source_id, **kwargs):
        v = str(tracker_source_id)
        return NS(
            deploy_alias=v,
            display_version=v,
            aliases=[v],
            digest=None,
            chart_version=v,
            chart_digest="sha256:" + "a" * 64,
            selection_revision="selection-" + v,
        )

    with patch.object(
        trigger,
        "_resolve_tracker_latest_target_details_from_storage",
        AsyncMock(side_effect=select),
    ):
        await trigger.enqueue_executor_binding_targets(db, cfg)
    args = db.enqueue_executor_projection_trigger_work.await_args.kwargs
    raw = canonical([trigger._revision_coordinates(t) for t in args["binding_targets"]])
    digest = args["current_identity_key"].removeprefix("bindings:")
    return {
        "bindings": bindings,
        "resolved_targets": args["binding_targets"],
        **preimage(raw, digest),
        "revision": f"{args['tracker_name']}:{args['current_identity_key']}",
    }


def approval(targets):
    evidence = plan.TargetEvidence(
        "runtime-test",
        "应用",
        {"image": "nginx", "limit": None},
        ({"service": "网关"}, {"service": "api"}),
        "workload_images",
    )
    samples = [
        {},
        {"targets": [], "auto_update_policy": "all"},
        {"targets": None, "auto_update_policy": None},
        {
            "targets": targets,
            "policy_bindings": [{"service": "网关"}, {"service": "api"}],
        },
    ]
    out = []
    original = plan.fingerprint
    for sample in samples:
        task = {"id": 11, "payload": {"config_identity": "合成", **sample}}
        calls = []

        def record(value):
            digest = original(value)
            calls.append(preimage(canonical(value), digest))
            return digest

        with patch.object(plan, "fingerprint", side_effect=record):
            digest = plan.plan_fingerprint(task, evidence)
        assert digest == calls[-1]["sha256"]
        out.append({"task": task, "evidence": asdict(evidence), "hash_steps": calls})
    assert out[0]["hash_steps"] == out[1]["hash_steps"] != out[2]["hash_steps"]
    return out


assert __version__ == "1.1.19"
rev = asyncio.run(revision())
print(
    json.dumps(
        {
            "version": __version__,
            "versions": versions(),
            "patterns": patterns(),
            "desired": rev,
            "approval": approval(rev["resolved_targets"]),
        },
        ensure_ascii=False,
        indent=2,
        sort_keys=True,
    )
)
