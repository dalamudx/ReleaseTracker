import json
from releasetracker.services.ssh_compose_plan import SSHComposeTarget
from releasetracker.services.ssh_compose_deploy import compose_args

base = dict(
    project="fixture",
    working_dir="/owned/project",
    config_files=["compose.yaml"],
    env_files=[],
    profiles=[],
    tool="docker_compose",
    write_strategy="source",
)
rows = []
for ext in (
    {},
    {"tool": "docker-compose"},
    {"tool": "podman_compose"},
    {"tool": "podman-compose"},
    {"tool": "auto"},
    {
        "config_files": ["one.yml", "two.yml"],
        "env_files": [".env", "private/staged env"],
        "profiles": ["web", "v2.0"],
        "write_strategy": "override",
    },
    {"write_strategy": "override"},
    {"config_files": ["../elsewhere.yml"]},
    {"config_files": ["a.yml", "./a.yml"]},
    {"env_files": ["compose.yaml"]},
    {"config_files": [".releasetracker-fixture.override.yml"]},
    {"working_dir": "relative"},
    {"project": "bad project"},
    {"profiles": ["--help"]},
    {"discovery_id": "bad"},
):
    val = base | ext
    for exists in (False, True):
        try:
            target = SSHComposeTarget(**val)
            args = compose_args(
                target,
                [target.path(v) for v in target.env_files],
                override_exists=exists,
            )
        except ValueError:
            args = None
        rows.append(dict(target=val, exists=exists, args=args))
for env in (None, "", "TAG=1"):
    for exists in (False, True):
        target = SSHComposeTarget(
            **(base | {"write_strategy": "override", "profiles": ["web"]})
        )
        dotenv = target.path(".env")
        inputs = {dotenv: env, target.override_file: "" if exists else None}
        args = compose_args(
            target, [dotenv] if env is not None else [], override_exists=exists
        )
        rows.append(
            dict(target=target.model_dump(), exists=exists, inputs=inputs, args=args)
        )
print(json.dumps(rows))
