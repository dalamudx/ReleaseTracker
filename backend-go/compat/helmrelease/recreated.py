"""Replay two real Helm installations' public facts; never access a cluster in the baseline container."""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter


async def main():
    v = json.loads(Path("/helm-facts.json").read_text())
    old = v["previous"]
    meta = v["metadata"]
    ns = v["status"]["namespace"]
    assert (
        old["Digest"] != v["replacement"]
        and old["Revision"] == meta["revision"] == 2
        and old["Version"] == meta["version"]
    )
    adapter = KubernetesRuntimeAdapter(
        RuntimeConnectionConfig(
            name="fixture",
            type="kubernetes",
            config={"in_cluster": True, "namespace": ns},
        ),
        apps_api=SimpleNamespace(),
    )
    ref = {
        "mode": "helm_release",
        "namespace": ns,
        "release_name": "fixture",
        "chart_name": "rt-chart",
        "chart_version": old["Version"],
        "chart_revision": old["Revision"],
        "chart_digest": old["Digest"],
    }
    calls = []

    def run(args):
        calls.append(args[0])
        assert args[0] in {"status", "get"}
        return json.dumps(v["status"] if args[0] == "status" else meta)

    adapter._run_helm_command = run
    value = await adapter.upgrade_helm_release(
        ref,
        chart_ref="rt-chart",
        chart_version=old["Version"],
        repo_url="https://example.invalid/fixture",
        expected_digest=old["Digest"],
    )
    assert not value.updated and calls
    print(
        "1.1.19: same chart version and reused revision => no change; no archive pull or upgrade. Live fixture independently verified different package and ConfigMap."
    )


asyncio.run(main())
