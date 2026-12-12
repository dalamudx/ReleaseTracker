"""Replay released read-only discovery over deterministic engine replies; never open an SSH connection."""

import asyncio
from contextlib import asynccontextmanager
import json
import shlex
from types import SimpleNamespace
from releasetracker.services import ssh_compose_discovery as discover
from releasetracker.services import ssh_compose_ownership as ownership


async def run(mode):
    commands = {}
    ids = [f"{n + 1:064x}" for n in range(201 if mode == "truncate" else 2)]

    async def command(argv):
        ok = True
        out = ""
        err = ""
        if argv[-1] == "version":
            ok = (
                argv[:2] == ["docker", "compose"]
                or (mode == "choice" and argv[0] == "docker-compose")
                or (mode == "wrapper" and argv[0] in ("podman", "podman-compose"))
            )
            if mode == "wrapper" and argv[:2] in (
                ["docker", "compose"],
                ["podman", "compose"],
            ):
                err = 'Executing external compose provider "/usr/bin/podman-compose"'
        elif argv == ["sh", "-c", "command -v podman-compose"]:
            out = "/usr/bin/podman-compose"
        elif argv[1] == "info":
            if len(argv) > 2:
                out = json.dumps(
                    {"ID": "fixture-daemon"}
                    if argv[0] == "docker"
                    else {
                        "host": {"serviceIsRemote": False},
                        "store": {"graphRoot": "/fixture"},
                    }
                )
        elif argv[0] == "cat":
            out = "a" * 32
        elif argv[1] == "ps":
            out = "\n".join(ids if mode != "bad-id" else ["not-an-id"])
        elif argv[1] == "inspect":
            rows = []
            for cid in argv[4:]:
                n = int(cid, 16)
                prefix = "com.docker.compose."
                labels = {
                    prefix + "project": "sample",
                    prefix + "service": "one" if n % 2 else "two",
                    prefix + "project.working_dir": "/srv/test",
                    prefix + "project.config_files": "compose.yml"
                    if n % 2
                    else "/srv/test/compose.yml",
                    "not_returned": "synthetic-private-value",
                }
                if mode == "override":
                    labels[prefix + "project.config_files"] += (
                        ",.releasetracker-sample.override.yml"
                    )
                if mode == "conflict" and n == 2:
                    labels[prefix + "project.environment_file"] = "other.env"
                if mode == "oneoff" and n == 2:
                    labels[prefix + "oneoff"] = "True"
                if mode == "bad-label" and n == 2:
                    labels[prefix + "project"] = False
                if mode == "missing-files":
                    labels.pop(prefix + "project.config_files")
                rows.append(json.dumps(labels))
            out = "\n".join(rows[:-1] if mode == "short" else rows)
        else:
            raise AssertionError(argv)
        commands[shlex.join(argv)] = dict(out=out, stderr=err, ok=ok)
        return SimpleNamespace(exit_status=0 if ok else 1, stdout=out, stderr=err)

    @asynccontextmanager
    async def session(*_):
        yield SimpleNamespace(run=command)

    async def occupants(*_):
        return []

    discover.open_ssh_session = session
    ownership.ownership.occupants = occupants
    result = await discover.discover_compose_projects(None, SimpleNamespace(id=None))
    return dict(mode=mode, commands=commands, result=result)


async def main():
    print(
        json.dumps(
            [
                await run(mode)
                for mode in (
                    "normal",
                    "choice",
                    "wrapper",
                    "override",
                    "conflict",
                    "oneoff",
                    "missing-files",
                    "bad-label",
                    "bad-id",
                    "short",
                    "truncate",
                )
            ]
        )
    )


asyncio.run(main())
