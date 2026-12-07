"""Released plan identities and artifact proofs. Inputs are synthetic and contain no runtime secrets."""

from copy import deepcopy
import json
from types import SimpleNamespace
from releasetracker.services.deployment_plan import (
    TargetEvidence,
    plan_fingerprint,
    public_summary,
)
from releasetracker.services.deploy_tasks import _already_current
from releasetracker.services.deployment_diff import configuration_state
from releasetracker.services.deployment_version_evidence import targets_verified
from releasetracker.services.version_policy import version_policy_reason

key = "test-only-identity"
store = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret=key))
a = "sha256:" + "a" * 64
b = "sha256:" + "b" * 64
rows = []


def add(label, p, e):
    ev = TargetEvidence(**e)
    task = {"id": 4, "payload": p, "target_label": "fixture 测试"}
    rows.append(
        dict(
            label=label,
            payload=p,
            evidence=e,
            identity=ev.identity_key,
            evidence_hash=ev.evidence_hash,
            fingerprint=plan_fingerprint(task, ev),
            verified=targets_verified(task, ev),
            already_current=(
                _already_current(
                    SimpleNamespace(
                        target_ref={"mode": e["configuration"].get("mode")}
                    ),
                    ev,
                    task,
                )
                if label.startswith("window-")
                else None
            ),
            reason=version_policy_reason(task, ev) or "",
            configuration_hash=configuration_state(store, ev.configuration),
            summary=public_summary(task, ev),
            ownership=ev.ownership_reason("me", "target") or "",
        )
    )


target = dict(source_id=1, channel="stable", target=["1.2", a], deploy_alias="1")
binding = dict(
    tracker_source_id=1, channel_name="stable", service="web", deploy_alias="1"
)
p = dict(
    config_identity="fixture",
    targets=[target],
    selection_revision="r1",
    policy_bindings=[binding],
)
proof = dict(
    source_id=1,
    channel_name="stable",
    service="web",
    target=["1.2", a],
    same_artifact=True,
)
e = dict(
    runtime_identity="fixture-engine",
    target_identity="fixture-target",
    configuration={
        "current_services": {"web": "nginx:1.2"},
        "metadata": {"annotations": {"releasetracker.io/managed-by": "me"}},
        "labels": ["app=测试", "releasetracker.io/schema=1"],
        "revision": 8,
    },
    markers=[{"x": "🌿"}, {"id": "x"}],
    recovery="workload_images",
    version_evidence=[proof],
    desired_configuration_hash="fixture-hash",
)
add("matching", p, e)
for name in [
    "digest-changed",
    "unproven",
    "alias-rebound",
    "missing-service",
    "subset-proven",
    "two-sources",
    "wrong-source",
    "single-container",
    "helm-match",
    "helm-mismatch",
    "helm-no-digest",
    "empty-targets",
    "new-selection",
    "user-label",
    "user-value",
    "only-runtime-marker",
]:
    q, v = deepcopy(p), deepcopy(e)
    t = q["targets"][0]
    f = v["version_evidence"][0]
    if name == "digest-changed":
        t["target"][1] = b
    if name == "unproven":
        f["same_artifact"] = False
    if name == "alias-rebound":
        t["deploy_alias"] = "new"
    if name == "missing-service":
        q["policy_bindings"].append({**binding, "service": "api"})
    if name == "subset-proven":
        q["policy_bindings"].append(
            {**binding, "service": "api", "tracker_source_id": 2}
        )
    if name == "two-sources":
        q["targets"].append({**target, "source_id": 2})
        q["policy_bindings"].append(
            {**binding, "tracker_source_id": 2, "service": "api"}
        )
        v["version_evidence"].append({**proof, "source_id": 2, "service": "api"})
    if name == "wrong-source":
        f["source_id"] = 2
    if name == "single-container":
        v["recovery"] = "container_config"
        f["service"] = None
    if name.startswith("helm"):
        v["recovery"] = "helm_revision"
        t.update(
            chart_version="1.2", chart_digest=None if name == "helm-no-digest" else a
        )
        v["configuration"] = {
            "chart_name": "fixture",
            "current_chart_version": "1.2",
            "chart_version": "1.2",
            "current_chart_digest": b if name == "helm-mismatch" else a,
            "helm_configuration": {
                "schema": 1,
                "values": {"custom-key": ["b", "a"]},
                "manifest": "unused",
            },
        }
    if name == "empty-targets":
        q["targets"] = []
    if name == "new-selection":
        q["selection_revision"] = "r2"
    if name == "user-label":
        v["configuration"]["labels"][0] = "app=changed"
    if name == "user-value":
        v["configuration"]["nested"] = {"args": ["fixture argument"]}
    if name == "only-runtime-marker":
        v["configuration"]["metadata"]["annotations"][
            "releasetracker.io/managed-by"
        ] = "changed"
    add(name, q, v)
for label, current, wanted, policy, manual, aliases, pattern in [
    ("patch", "1.2.0", "1.2.1", "patch", False, [], None),
    ("minor-block", "1.2.0", "1.3.0", "patch", False, [], None),
    ("minor-ok", "1.2.0", "1.3.0", "minor", False, [], None),
    ("major-block", "1.0", "2.0", "minor", False, [], None),
    ("manual-forward", "1.2", "2.0", "patch", True, [], None),
    ("manual-downgrade", "2.0", "1.2", "all", True, [], None),
    ("auto-downgrade", "2.0", "1.2", "all", False, [], None),
    ("manual-unknown", "latest", "2.0", "all", True, [], None),
    ("pre-release", "1.2", "2.0.0-rc.1", "all", False, [], None),
    ("alias-proof", "latest", "1.2.3", "patch", False, ["1.2.2", "1.2.2"], None),
    ("mixed-alias", "latest", "2.0", "all", False, ["1.2", "2.1"], None),
    ("compared-equal", "1.2", "1.2.0", "patch", False, [], None),
    (
        "extracted-up",
        "build-10",
        "build-11",
        "patch",
        False,
        [],
        r"build-(?P<version>\d+)",
    ),
    (
        "extracted-major",
        "build-10",
        "build-11",
        "all",
        False,
        [],
        r"build-(?P<version>\d+)",
    ),
    (
        "extracted-down",
        "build-10",
        "build-9",
        "all",
        True,
        [],
        r"build-(?P<version>\d+)",
    ),
    ("no-lookup-from-digest", "latest", "3.0", "all", False, [], None),
    ("integer-versus-version", "2", "2.0", "all", False, [], None),
]:
    q, v = deepcopy(p), deepcopy(e)
    q.update(manual=manual, auto_update_policy=policy)
    q["targets"][0]["target"] = [wanted, a]
    v["configuration"]["current_services"]["web"] = (
        "registry.invalid:5000/ns/demo:" + current + "@" + b
    )
    v["version_evidence"][0].update(
        target=[wanted, a],
        same_artifact=False,
        aliases=aliases,
        channel={"include_pattern": pattern},
    )
    add(label, q, v)
for label, markers in [
    ("markers-empty", []),
    (
        "markers-owned",
        [
            {
                "releasetracker.io/managed-by": "me",
                "releasetracker.io/target-id": "target",
                "releasetracker.io/schema": "1",
            }
        ],
    ),
    ("markers-foreign", [{"releasetracker.io/managed-by": "other"}]),
    ("markers-conflict", [{"releasetracker.io/target-id": "other"}]),
    ("markers-schema", [{"releasetracker.io/schema": "2"}]),
    ("markers-partial", [{"releasetracker.io/managed-by": "me"}]),
    ("markers-malformed", [{"releasetracker.io/managed-by": 42}]),
    (
        "markers-mixed",
        [
            {
                "releasetracker.io/managed-by": "me",
                "releasetracker.io/target-id": "target",
                "releasetracker.io/schema": "1",
            },
            {},
        ],
    ),
]:
    v = deepcopy(e)
    v["markers"] = markers
    add(label, p, v)
v = deepcopy(e)
v["configuration_diff"] = {"schema": 1, "truncated": False, "changes": []}
add("public-empty-diff", p, v)
for label in [
    "current",
    "unproven",
    "missing-service",
    "different",
    "truncated",
    "helm-receipt",
    "helm-legacy",
]:
    q, v = deepcopy(p), deepcopy(e)
    v["configuration_diff"] = {"lines": [], "truncated": label == "truncated"}
    if label == "unproven":
        v["version_evidence"][0]["same_artifact"] = False
    if label == "missing-service":
        q["policy_bindings"].append({**binding, "service": "api"})
    if label == "different":
        v["configuration_diff"]["lines"] = [
            {"path": "image", "op": "+", "value": "nginx:2"}
        ]
    if label.startswith("helm-"):
        v["recovery"] = "helm_revision"
        q["targets"][0].update(chart_version="1.2", chart_digest=None)
        v["configuration"] = {"mode": "helm_release", "current_chart_version": "1.2"}
        if label == "helm-receipt":
            v["configuration"].update(
                helm_revision_uid="test-uid", current_chart_digest=a
            )
    add("window-" + label, q, v)
print(json.dumps(rows))
