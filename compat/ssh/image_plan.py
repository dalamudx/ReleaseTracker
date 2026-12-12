import copy
import json
from releasetracker.services.deployment_diff import protected_state, configuration_state
from releasetracker.services.recovery_diff import _normalize
from types import SimpleNamespace
from releasetracker.services.ssh_compose_plan import SSHComposeTarget, build_plan
from releasetracker.services.ssh_transport import SSHOperationError

project = SSHComposeTarget(
    project="fixture",
    working_dir="/owned",
    config_files=["compose.yml"],
    tool="docker_compose",
)
path = "/owned/compose.yml"
base = 'services: {a: {image: "nginx:1"}, b: {image: nginx:1}}\n'
rendered = {"services": {s: {"image": "nginx:1"} for s in ["a", "b"]}}
rows = []
for label, raw, targets in [
    ("one", base, {"b": "nginx:2"}),
    ("env-appears", base, {"b": "nginx:2"}),
    ("env-content", base, {"b": "nginx:2"}),
    ("two", base, {"a": "nginx:0", "b": "nginx:2"}),
    ("unchanged", base, {"b": "nginx:1"}),
    ("crlf", "services:\r\n  b:\r\n    image: 'nginx:1' # keep\r\n", {"b": "nginx:2"}),
    ("unicode", base.replace("services:", "其他: 内容\nservices:"), {"b": "nginx:2"}),
    ("unknown", base, {"c": "x:1"}),
    (
        "alias",
        base.replace("{image: nginx:1}", "&other {image: nginx:1}"),
        {"b": "nginx:2"},
    ),
    (
        "duplicate",
        base.replace("image: nginx:1", "image: old, image: nginx:1"),
        {"b": "nginx:2"},
    ),
    ("bad-image", base, {"b": "x:2 foo"}),
    ("empty", base, {}),
    ("bad-render", base, {"b": "nginx:2"}),
    ("peer-command", base, {"b": "nginx:2"}),
    ("new-volume", base, {"b": "nginx:2"}),
]:
    summary = None
    dotenv = {"env-appears": "", "env-content": "KEY=private fixture\r\n"}.get(label)
    actual = copy.deepcopy(rendered)
    valid = plan = False
    staged = ""
    try:
        v = build_plan(project, {path: raw}, rendered, {}, {}, targets)
        plan = True
        v.files["/owned/.env"] = dotenv
        summary = v.public_summary()
        staged = v.changes[0].after if v.changes else raw
        for s, img in targets.items():
            actual["services"][s]["image"] = img
        if label == "bad-render":
            actual["services"]["b"]["image"] = "nginx:1"
        if label == "peer-command":
            actual["services"]["a"]["command"] = ["unexpected"]
        if label == "new-volume":
            actual["volumes"] = {"new": {}}
        v.validate_rendered(actual)
        valid = True
    except SSHOperationError:
        pass
    rows.append(
        dict(
            name=label,
            dotenv=dotenv,
            summary=summary,
            raw=raw,
            rendered=rendered,
            targets=targets,
            staged=staged,
            actual=actual,
            plan=plan,
            valid=valid,
        )
    )
# One synthetic project per case. Never capture the operator's environment in oracle fixtures.

for label in (
    "env-tag",
    "full-image",
    "implicit-env",
    "export-crlf",
    "no-final-newline",
    "two-env-last",
    "two-env-first",
    "shared-image",
    "shared-command",
    "process-wins",
    "duplicate",
    "comment",
    "quoted",
    "bad-quote",
    "missing",
    "default",
    "prefix-mismatch",
    "digest-in-tag",
    "same",
    "two-in-one",
    "two-files",
    "source-and-env",
    "unrelated-env",
):
    envnames = ["one.env"]
    envs = {"/owned/one.env": "TAG=1\n"}
    expression = "nginx:${TAG}"
    aexpr = "nginx:1"
    aextra = ""
    targets = {"b": "nginx:2"}
    proc = {}
    if label == "full-image":
        expression = "$IMAGE"
        envs = {"/owned/one.env": "IMAGE=nginx:1\n"}
        targets["b"] = "nginx@sha256:" + "4" * 64
    if label == "implicit-env":
        envnames = []
        envs = {"/owned/.env": "TAG=1\n"}
    if label == "export-crlf":
        envs = {"/owned/one.env": "# keep\r\n export TAG = 1\r\nOTHER=private\r\n"}
    if label == "no-final-newline":
        envs = {"/owned/one.env": "TAG=1"}
    if label in ("two-env-last", "two-env-first"):
        envnames += ["two.env"]
        envs["/owned/two.env"] = "TAG=1\n" if label == "two-env-last" else "OTHER=1\n"
    if label == "shared-image":
        aexpr = expression
    if label == "shared-command":
        aextra = "\n    command: ${TAG}"
    if label == "process-wins":
        proc = {"TAG": "1"}
    if label == "duplicate":
        envs["/owned/one.env"] = "TAG=0\nTAG=1\n"
    if label == "comment":
        envs["/owned/one.env"] = "TAG=1 # before\n"
    if label == "quoted":
        envs["/owned/one.env"] = 'TAG="1"\n'
    if label == "bad-quote":
        envs["/owned/one.env"] = 'TAG="1\n'
    if label in ("missing", "default"):
        envs["/owned/one.env"] = "OTHER=unused\n"
    if label == "default":
        expression = "nginx:${TAG:-1}"
    if label == "prefix-mismatch":
        targets["b"] = "other:2"
    if label == "digest-in-tag":
        targets["b"] = "nginx:2@sha256:" + "4" * 64
    if label == "same":
        targets["b"] = "nginx:1"
    if label in ("two-in-one", "two-files"):
        aexpr = "nginx:${OTHER}"
        targets["a"] = "nginx:3"
        if label == "two-in-one":
            envs["/owned/one.env"] += "OTHER=1\n"
        else:
            envnames += ["two.env"]
            envs["/owned/two.env"] = "OTHER=1\n"
    if label == "source-and-env":
        targets["a"] = "nginx:3"
    if label == "unrelated-env":
        envs["/owned/one.env"] += "KEY=private-fixture\n"
    raw = (
        f"services:\n  a:\n    image: {aexpr}{aextra}\n  b:\n    image: {expression}\n"
    )
    proj = project.model_copy(update={"env_files": envnames})
    staged = ""
    summary = None
    ok = False
    actual = copy.deepcopy(rendered)
    try:
        v = build_plan(proj, {path: raw}, rendered, envs, proc, targets)
        staged = v.changes[0].after if v.changes else raw
        summary = v.public_summary()
        for s, image in targets.items():
            actual["services"][s]["image"] = image
        v.validate_rendered(actual)
        ok = True
    except SSHOperationError:
        pass
    rows.append(
        dict(
            name=label,
            variable=True,
            envfiles=envnames,
            raw=raw,
            inputs={path: raw, **envs},
            process=proc,
            rendered=rendered,
            targets=targets,
            staged=staged,
            actual=actual,
            plan=ok,
            valid=ok,
            summary=summary,
        )
    )

storage = SimpleNamespace(
    system_key_manager=SimpleNamespace(jwt_secret="fixture-state-only")
)
for row in rows:
    if not row["plan"]:
        continue
    inputs = row.get("inputs", {path: row["raw"], "/owned/.env": row.get("dotenv")})
    target = project.model_copy(update={"env_files": row.get("envfiles", [])})
    before = _normalize({"compose": row["rendered"]})
    after = copy.deepcopy(before)
    for name, image in row["targets"].items():
        after["compose"]["services"][name]["image"] = image
    from releasetracker.services.recovery_diff import changed_lines
    lines, truncated = changed_lines(before, after)
    row["diff"] = dict(scope="ssh_files", lines=lines, truncated=truncated)
    row["proof"] = dict(
        state=protected_state(
            storage,
            dict(
                files=inputs,
                configuration=before,
                target=target.model_dump(mode="json"),
            ),
        ),
        current=configuration_state(storage, before),
        desired=configuration_state(storage, after),
    )
print(json.dumps(rows))
