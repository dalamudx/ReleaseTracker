"""Replay two real Helm installations' public facts; never access a cluster in the baseline container."""

import asyncio
import hashlib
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

    # Exercise the released archive protocol with synthetic CLI replies, not a cluster write.
    archive = b"optional-index-digest-fixture"
    for expected in (None, ""):
        calls.clear()
        adapter._run_helm_command = run
        unchanged = await adapter.upgrade_helm_release(
            ref,
            chart_ref="rt-chart",
            chart_version=old["Version"],
            repo_url="https://example.invalid/fixture",
            expected_digest=expected,
        )
        assert not unchanged.updated and "pull" not in calls
        calls.clear()
        upgraded = False

        def archive_run(args):
            nonlocal upgraded
            calls.append(args[0])
            if args[0] == "pull":
                destination = Path(args[args.index("--destination") + 1])
                (destination / "rt-chart-1.2.0.tgz").write_bytes(archive)
                return ""
            if args[0] == "upgrade":
                assert Path(args[2]).read_bytes() == archive
                upgraded = True
                return json.dumps({"name": "fixture", "namespace": ns, "version": 3})
            if args[0] == "status":
                return json.dumps({**v["status"], "version": 3 if upgraded else 2})
            assert args[:2] == ["get", "metadata"]
            return json.dumps(
                {
                    **meta,
                    "version": "1.2.0" if upgraded else old["Version"],
                    "revision": 3 if upgraded else 2,
                }
            )

        adapter._run_helm_command = archive_run
        adapter._ensure_helm_marker_target = lambda _ref: None
        adapter._apply_helm_managed_markers = lambda _ref: None
        updated = await adapter.upgrade_helm_release(
            ref,
            chart_ref="rt-chart",
            chart_version="1.2.0",
            repo_url="https://example.invalid/fixture",
            expected_digest=expected,
        )
        assert updated.updated and updated.artifact_revision == 3
        assert (
            updated.artifact_digest == "sha256:" + hashlib.sha256(archive).hexdigest()
        )
        assert calls.count("pull") == calls.count("upgrade") == 1
    print(
        "1.1.19: absent/empty index digest skips an unchanged version; a new version records the downloaded archive SHA256. Four synthetic CLI cases; no runtime write."
    )


asyncio.run(main())
