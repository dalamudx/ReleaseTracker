"""Compare released managed-override bytes and public plan IDs without connecting to a host."""

import copy
import json
from releasetracker.services.ssh_compose_plan import SSHComposeTarget, build_plan
from releasetracker.services.ssh_transport import SSHOperationError

p = SSHComposeTarget(
    working_dir="/srv",
    project="sample",
    tool="docker_compose",
    config_files=["base.yml", "site.yml"],
    write_strategy="override",
)
files = {
    "/srv/base.yml": "services: {s2: {image: nginx:1}, s10: {image: nginx:1}}\n",
    "/srv/site.yml": "services: {s2: {environment: {KEY: value}}}\n",
}
rendered = {
    "services": {
        "s2": {"image": "nginx:1", "environment": {"KEY": "value"}},
        "s10": {"image": "nginx:1"},
    }
}
old = "services:\n  s2:\n    image: nginx:1\n    labels:\n      releasetracker.io/schema: '1'\n"
rows = []


def recovery(plan):
    from hashlib import sha256
    from releasetracker.services.ssh_compose_plan import fingerprint

    connection = dict(
        host="fixture.invalid",
        port=22,
        username="reader",
        host_key="fixture-pin",
        proxy_connection_id=None,
    )
    return dict(
        target=plan.target.model_dump(),
        connection_id=7,
        host_key=connection["host_key"],
        connection_identity=connection,
        lock_token="a" * 32,
        lock_path="/srv/.releasetracker-"
        + sha256(b"/srv\x00sample").hexdigest()[:20]
        + ".lock",
        changes=[
            dict(path=c.path, before=c.before, after_sha256=fingerprint(c.after))
            for c in plan.changes
        ],
        inputs={k: fingerprint(v) for k, v in plan.files.items()},
        previous_images={
            k: plan.rendered["services"][k]["image"] for k in plan.targets
        },
        plan_id=plan.public_summary()["plan_id"],
        managed_markers={},
    )


for name, prior, targets in [
    ("new", None, {"s2": "nginx:2"}),
    ("two", None, {"s2": "nginx:2", "s10": "nginx:10"}),
    ("keep-other", old, {"s10": "nginx:2"}),
    ("unchanged-image", old, {"s2": "nginx:1"}),
    ("digest", None, {"s2": "registry.example:5000/a@sha256:" + "b" * 64}),
    ("unknown", None, {"missing": "nginx:2"}),
    (
        "foreign-option",
        "services: {s2: {image: nginx:1, privileged: true}}",
        {"s2": "nginx:2"},
    ),
    (
        "foreign-label",
        old.replace("releasetracker.io/schema", "example"),
        {"s2": "nginx:2"},
    ),
    ("extra-section", old + "volumes: {}\n", {"s2": "nginx:2"}),
    ("empty", None, {}),
]:
    inputs = {**files, "/srv/.env": None, p.override_file: prior}
    summary, staged = None, ""
    try:
        plan = build_plan(p, files, rendered, {}, {}, targets, override=prior)
        plan.files["/srv/.env"] = None
        summary = plan.public_summary()
        staged = plan.changes[0].after if plan.changes else prior
    except SSHOperationError:
        pass
    actual = copy.deepcopy(rendered)
    if summary:
        for s, img in targets.items():
            actual["services"][s]["image"] = img
        plan.validate_rendered(actual)
    rows.append(
        dict(
            name=name,
            target=p.model_dump(),
            inputs=inputs,
            rendered=rendered,
            targets=targets,
            summary=summary,
            staged=staged,
            recovery=recovery(plan) if summary else None,
            actual=actual,
        )
    )
for name, base, site, targets in [
    (
        "source-overlay-image",
        "services: {s2: {image: nginx:0}}",
        "services: {s2: {image: nginx:1}}",
        {"s2": "nginx:2"},
    ),
    (
        "source-base-image",
        files["/srv/base.yml"],
        files["/srv/site.yml"],
        {"s2": "nginx:2"},
    ),
    (
        "source-top-level-only",
        files["/srv/base.yml"],
        "volumes: {cache: {}}",
        {"s2": "nginx:2"},
    ),
    (
        "source-nochange",
        files["/srv/base.yml"],
        files["/srv/site.yml"],
        {"s2": "nginx:1"},
    ),
    (
        "source-split",
        files["/srv/base.yml"],
        "services: {s2: {image: nginx:1}}",
        {"s2": "nginx:2", "s10": "nginx:10"},
    ),
    (
        "source-dotenv-two",
        'services: {s2: {image: "nginx:${TWO}"}}',
        'services: {s10: {image: "nginx:${TEN}"}}',
        {"s2": "nginx:2", "s10": "nginx:10"},
    ),
    (
        "source-shared-env",
        'services: {s2: {image: "nginx:${TWO}"}}',
        'services: {s10: {environment: {X: "${TWO}"}}}',
        {"s2": "nginx:2"},
    ),
    (
        "source-shadowed-variable",
        'services: {s2: {image: "nginx:${TWO}"}}',
        'services: {s2: {image: "nginx:${TWO}"}}',
        {"s2": "nginx:2"},
    ),
]:
    project = p.model_copy(update={"write_strategy": "source"})
    inputs = {"/srv/base.yml": base, "/srv/site.yml": site}
    env = {"/srv/.env": "TWO=1\r\nTEN=1\r\n"}
    summary = None
    staged = ""
    actual = copy.deepcopy(rendered)
    try:
        plan = build_plan(project, inputs, rendered, env, {}, targets)
        summary = plan.public_summary()
        staged = plan.changes[0].after if plan.changes else base
        for s, img in targets.items():
            actual["services"][s]["image"] = img
        plan.validate_rendered(actual)
    except SSHOperationError:
        pass
    rows.append(
        dict(
            name=name,
            target=project.model_dump(),
            inputs=inputs | env,
            rendered=rendered,
            targets=targets,
            summary=summary,
            staged=staged,
            recovery=recovery(plan) if summary else None,
            actual=actual,
        )
    )
print(json.dumps(rows))
