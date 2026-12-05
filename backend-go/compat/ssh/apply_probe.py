"""Real SSH/SFTP and Compose rendering; controlled engine replies, never a daemon."""

import asyncio
import hashlib
import json
import os
import re
import shlex

CASES = ("source", "override", "denied", "uncertain", "stale", "pull-failed")
BODY = "services:\n  a: {image: 'nginx:1'}\n  b: {image: 'nginx:1'}\n"


def setup(root):
    for mode in CASES:
        directory = root / ("apply-" + mode)
        directory.mkdir()
        (directory / "compose.yml").write_text(BODY)
        (directory / "state.json").write_text(json.dumps({"pull": 0, "up": 0}))


async def probe(process, root):
    command = shlex.split(process.command)
    if len(command) == 5 and command[:4] == ["mkdir", "-m", "700", "--"]:
        lock = command[4]
        for mode in CASES:
            directory = "/apply-" + mode
            expected = (
                directory
                + "/.releasetracker-"
                + hashlib.sha256((directory + "\0apply").encode()).hexdigest()[:20]
                + ".lock"
            )
            if lock == expected:
                try:
                    (root / lock.lstrip("/")).mkdir(mode=0o700)
                except FileExistsError:
                    process.exit(1)
                else:
                    process.exit(0)
                return True
    if (
        len(command) < 4
        or command[0] != "cd"
        or command[2] != "&&"
        or command[1] not in ["/apply-" + m for m in CASES]
    ):
        return False
    virtual = command[1]
    mode = virtual.removeprefix("/apply-")
    directory = root / virtual.lstrip("/")
    state_path = directory / "state.json"
    state = json.loads(state_path.read_text())
    args = command[3:]
    output = ""
    if args == ["env", "-0"]:
        pass
    elif args == ["docker", "compose", "up", "--help"]:
        output = "--no-deps --no-build --force-recreate"
    elif args == ["docker", "pull", "nginx:2"]:
        state["pull"] += 1
        state_path.write_text(json.dumps(state))
        if mode == "pull-failed":
            process.stderr.write("fixture-private-pull-error")
            process.exit(1)
            return True
    elif args == ["docker", "image", "inspect", "--format", "{{.Id}}", "nginx:2"]:
        output = "sha256:" + "2" * 64
    elif args[:2] == ["docker", "ps"]:
        assert args == [
            "docker",
            "ps",
            "--all",
            "--no-trunc",
            "--filter",
            args[5],
            "--filter",
            "label=com.docker.compose.service=b",
            "--format",
            "{{.ID}}",
        ]
        assert args[5] in (
            "label=com.docker.compose.project=apply",
            "label=io.podman.compose.project=apply",
        )
        output = (
            ("4" if state["up"] else "3") * 64
            if args[5].startswith("label=com.docker")
            else ""
        )
    elif args[:2] == ["docker", "inspect"]:
        cid = ("4" if state["up"] else "3") * 64
        assert args == ["docker", "inspect", cid]
        output = json.dumps(
            [
                {
                    "Id": cid,
                    "Image": "sha256:" + ("2" if state["up"] else "1") * 64,
                    "RestartCount": 0,
                    "Config": {
                        "Image": "nginx:2" if state["up"] else "nginx:1",
                        "Labels": {
                            "com.docker.compose.project": "apply",
                            "com.docker.compose.service": "b",
                        },
                    },
                    "State": {"Status": "running", "Running": True, "Dead": False},
                }
            ]
        )
    elif args[:4] == ["docker", "compose", "--project-name", "apply"]:
        if "up" in args:
            i = args.index("up")
            assert args[i:] == [
                "up",
                "-d",
                "--no-deps",
                "--no-build",
                "--force-recreate",
                "b",
            ]
            allowed = ["-f", virtual + "/compose.yml"]
            if mode == "override":
                allowed += ["-f", virtual + "/.releasetracker-apply.override.yml"]
            assert args[4:i] == allowed
            state["up"] += 1
            state_path.write_text(json.dumps(state))
            if mode == "uncertain":
                process.channel.get_connection().abort()
                return True
        else:
            assert args[-1] == "config"
            flags = args[4:-1]
            assert len(flags) % 2 == 0
            native = [
                "docker-compose",
                "--project-name",
                "apply",
                "--project-directory",
                str(directory),
            ]
            lock = (
                virtual
                + "/.releasetracker-"
                + hashlib.sha256((virtual + "\0apply").encode()).hexdigest()[:20]
                + ".lock"
            )
            for flag, name in zip(flags[::2], flags[1::2], strict=True):
                if flag == "--project-directory":
                    assert name == virtual
                    continue
                assert flag == "-f" and (
                    name
                    in (
                        virtual + "/compose.yml",
                        virtual + "/.releasetracker-apply.override.yml",
                    )
                    or re.fullmatch(re.escape(lock) + r"/\.stage-[a-f0-9]{32}", name)
                )
                native += ["-f", str(root / name.lstrip("/"))]
            child = await asyncio.create_subprocess_exec(
                *native,
                "config",
                "--format",
                "json",
                cwd=directory,
                env={
                    "PATH": os.environ["PATH"],
                    "HOME": str(root),
                    "TMPDIR": str(root),
                    "DOCKER_HOST": "unix://" + str(root / "absent.sock"),
                },
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.DEVNULL,
            )
            data, _ = await child.communicate()
            process.stdout.write(data.decode())
            process.exit(child.returncode)
            return True
    else:
        raise AssertionError("Unexpected deployment fixture command")
    process.stdout.write(output)
    process.exit(0)
    return True
