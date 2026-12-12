"""Replay the released SSH observer without connecting to any runtime."""

import asyncio
from copy import deepcopy
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, patch
import releasetracker.executors  # noqa: F401 - initialize the released adapter imports first
from releasetracker.services import deployment_readiness_probes as probes


def fixture():
    old = dict(
        id="a" * 64,
        image_id="sha256:" + "1" * 64,
        image="nginx:1",
        state=dict(
            Running=True, Status="running", Dead=False, Health=dict(Status="healthy")
        ),
        restart_count=0,
        healthcheck_configured=True,
    )
    now = dict(old, id="b" * 64, image_id="sha256:" + "2" * 64, image="nginx:2")
    current = dict(
        kind="ssh_compose",
        containers={"b": [now]},
        images={"b": "nginx:2"},
        counts={"b": 1},
    )
    verification = dict(
        baseline=dict(containers={"b": [old]}, counts={"b": 1}),
        target=deepcopy(current),
        services=[],
        readiness_context=dict(
            targets={"b": "nginx:2"}, expected={"b": now["image_id"]}, counts={"b": 1}
        ),
    )
    return deepcopy(current), verification


async def case(mode):
    current, v = fixture()
    now = current["containers"]["b"][0]
    submitted = v["target"]["containers"]["b"][0]
    state = now["state"]
    if mode == "missing-context":
        v.pop("readiness_context")
    elif mode in ("missing-expected", "missing-counts", "missing-targets"):
        v["readiness_context"].pop(mode.removeprefix("missing-"))
    elif mode == "config-changed":
        current["images"]["b"] = "nginx:1"
    elif mode == "missing-config":
        current["images"] = {}
    elif mode == "no-health":
        state.pop("Health")
        now["healthcheck_configured"] = False
    elif mode == "podman-health":
        state["Healthcheck"] = state.pop("Health")
    elif mode == "configured-no-report":
        state.pop("Health")
    elif mode == "restart-without-health":
        state.pop("Health")
        now.update(healthcheck_configured=False, restart_count=1)
    elif mode == "restart-with-health":
        now["restart_count"] = 1
    elif mode == "missing-restart-count":
        state.pop("Health")
        now["healthcheck_configured"] = False
        now.pop("restart_count")
    elif mode in ("unhealthy", "starting", "unknown-health", "empty-health"):
        state["Health"]["Status"] = {"unknown-health": "other", "empty-health": ""}.get(
            mode, mode
        )
    elif mode in ("exited", "dead"):
        state["Status"] = mode
    elif mode == "not-running":
        state["Running"] = False
    elif mode == "dead-flag":
        state["Dead"] = True
    elif mode == "runtime-image-ref-changed":
        now["image"] = "nginx:1"
    elif mode == "runtime-image-id-changed":
        now["image_id"] = "sha256:" + "3" * 64
    elif mode == "runtime-id-changed":
        now["id"] = "c" * 64
    elif mode == "missing-runtime":
        current["containers"]["b"] = []
    elif mode == "extra-replica":
        current["containers"]["b"].append(dict(now, id="c" * 64))
    elif mode == "missing-submitted-image":
        submitted.pop("image_id")
    elif mode == "missing-submitted-id":
        submitted.pop("id")
    elif mode == "submitted-count-mismatch":
        v["target"]["containers"]["b"].append(dict(submitted, id="c" * 64))
    elif mode in (
        "enroll",
        "enroll-empty-target",
        "enroll-wrong-image",
        "enroll-partial",
        "enroll-no-baseline",
        "old-container",
    ):
        v["target"] = deepcopy(v["baseline"])
        if mode == "enroll-empty-target":
            v["target"] = {}
        if mode == "enroll-wrong-image":
            now["image_id"] = "sha256:" + "3" * 64
        if mode == "enroll-partial":
            v["readiness_context"]["counts"]["b"] = 2
        if mode == "enroll-no-baseline":
            v["baseline"] = {}
            v["target"] = {}
        if mode == "old-container":
            now["id"] = "a" * 64
    elif mode == "skipped":
        v["baseline"] = deepcopy(current)
        v["services"] = [dict(service="b", status="skipped")]
    elif mode == "unskipped-old-target":
        v["baseline"] = deepcopy(current)
    elif mode in (
        "bool-count",
        "zero-count",
        "float-count",
        "string-count",
        "null-count",
        "fallback-count",
    ):
        count = {
            "bool-count": True,
            "zero-count": 0,
            "float-count": 1.0,
            "string-count": "1",
            "null-count": None,
            "fallback-count": None,
        }[mode]
        v["readiness_context"]["counts"]["b"] = count
        if mode == "fallback-count":
            v["baseline"].pop("counts")
    elif mode in (
        "baseline-bool-count",
        "baseline-string-count",
        "baseline-false-count",
    ):
        v["readiness_context"]["counts"]["b"] = None
        v["baseline"]["counts"]["b"] = {
            "baseline-bool-count": True,
            "baseline-string-count": "1",
            "baseline-false-count": False,
        }[mode]
    elif mode == "two-services":
        current["containers"]["c"] = [dict(now, id="d" * 64)]
        current["images"]["c"] = "nginx:2"
        v["readiness_context"]["targets"]["c"] = "nginx:2"
        v["readiness_context"]["expected"]["c"] = now["image_id"]
        v["readiness_context"]["counts"]["c"] = 1
        v["baseline"]["containers"]["c"] = [dict(now, id="e" * 64)]
        current["containers"]["b"][0]["state"]["Health"]["Status"] = "unhealthy"
    with patch.object(probes, "_capture_ssh", AsyncMock(return_value=current)):
        result = await probes._probe_ssh(None, SimpleNamespace(), v)
    return dict(mode=mode, current=current, verification=v, want=result)


async def main():
    modes = (
        "healthy",
        "missing-context",
        "missing-expected",
        "missing-counts",
        "missing-targets",
        "config-changed",
        "missing-config",
        "no-health",
        "podman-health",
        "configured-no-report",
        "restart-without-health",
        "restart-with-health",
        "missing-restart-count",
        "unhealthy",
        "starting",
        "unknown-health",
        "empty-health",
        "exited",
        "dead",
        "not-running",
        "dead-flag",
        "runtime-image-ref-changed",
        "runtime-image-id-changed",
        "runtime-id-changed",
        "missing-runtime",
        "extra-replica",
        "missing-submitted-image",
        "missing-submitted-id",
        "submitted-count-mismatch",
        "enroll",
        "enroll-empty-target",
        "enroll-wrong-image",
        "enroll-partial",
        "enroll-no-baseline",
        "old-container",
        "skipped",
        "unskipped-old-target",
        "bool-count",
        "zero-count",
        "float-count",
        "string-count",
        "null-count",
        "fallback-count",
        "baseline-bool-count",
        "baseline-string-count",
        "baseline-false-count",
        "two-services",
    )
    print(json.dumps([await case(m) for m in modes]))


asyncio.run(main())
