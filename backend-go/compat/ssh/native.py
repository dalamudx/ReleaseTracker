"""Pinned SSH/SFTP to a fresh DinD only; actual Compose updates and native readiness."""

from contextlib import asynccontextmanager
import asyncio
import hashlib
import json
import os
from pathlib import Path
import secrets
import shlex
import sys
import tempfile
import time
import uuid

sys.dont_write_bytecode = True

import asyncssh  # noqa: E402

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "backend/tests"))
from real_portainer_fixture import DIND_IMAGE, OLD_IMAGE, NEW_IMAGE, podman  # noqa: E402


@asynccontextmanager
async def fixture(root, strategy=None, write_barrier=None):
    engine = "rt-owned-ssh-" + uuid.uuid4().hex[:12]
    remote = root / "remote"
    remote.mkdir()
    password = secrets.token_urlsafe(24)
    key = asyncssh.generate_private_key("ecdsa-sha2-nistp256")
    owned_volumes = []
    cases = []
    volumes = []
    scenarios = (
        ("source", ""),
        ("override", ""),
        ("source", "verify_and_unlock"),
        ("override", "restore_files"),
    )
    for strategy, action in [(strategy, "")] if strategy else scenarios:
        name = strategy + ("-" + action if action else "")
        directory = "/owned-" + name
        local = remote / directory.lstrip("/")
        local.mkdir()
        body = "services:\n" + "".join(
            f'  {name}:\n    image: {OLD_IMAGE}\n    command: ["sleep", "infinity"]\n    stop_grace_period: 1s\n'
            for name in ("a", "b")
        )
        (local / "compose.yml").write_text(body)
        volumes += ["-v", f"{local}:{directory}:Z"]
        cases.append(
            dict(
                strategy=strategy,
                action=action,
                directory=directory,
                project="rt-" + name,
            )
        )

    async def docker(*args):
        return (
            await podman("exec", engine, "docker", *args, timeout=180)
        ).stdout.strip()

    def compose(c):
        return [
            "compose",
            "--project-name",
            c["project"],
            "-f",
            c["directory"] + "/compose.yml",
        ]

    async def identity(c, service):
        cid = await docker(
            "ps",
            "-aq",
            "--filter",
            "label=com.docker.compose.project=" + c["project"],
            "--filter",
            "label=com.docker.compose.service=" + service,
        )
        assert cid and "\n" not in cid
        obj = json.loads(await docker("inspect", cid))[0]
        return {k: obj[k] for k in ("Id", "Image", "Config")} | {
            "started": obj["State"]["StartedAt"]
        }

    class Server(asyncssh.SSHServer):
        def begin_auth(self, username):
            return True

        def password_auth_supported(self):
            return True

        def validate_password(self, username, supplied):
            return username == "fixture" and supplied == password

    async def command(process):
        argv = shlex.split(process.command)
        allowed = argv == ["docker", "info", "--format", "{{json .}}"]
        for c in cases:
            directory = c["directory"]
            lock = (
                directory
                + "/.releasetracker-"
                + hashlib.sha256(
                    (directory + "\0" + c["project"]).encode()
                ).hexdigest()[:20]
                + ".lock"
            )
            allowed |= argv == ["mkdir", "-m", "700", "--", lock]
            if argv[:3] == ["cd", directory, "&&"]:
                tail = argv[3:]
                allowed |= tail == ["env", "-0"] or (
                    len(tail) > 1
                    and tail[0] == "docker"
                    and tail[1] in ("compose", "pull", "image", "inspect", "ps")
                )
        assert allowed, "Unexpected fixture command"
        if write_barrier is not None and "up" in argv and "--no-deps" in argv:
            # Both independent engines must pass their durable checkpoint before either update runs.
            await asyncio.wait_for(write_barrier.wait(), 30)
        child = await asyncio.create_subprocess_exec(
            "podman",
            "exec",
            engine,
            "sh",
            "-c",
            process.command,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        try:
            out, err = await asyncio.wait_for(child.communicate(), 180)
            process.stdout.write(out.decode())
            process.stderr.write(err.decode())
            if "up" in argv and "--no-deps" in argv:
                selected = next(
                    c for c in cases if argv[:3] == ["cd", c["directory"], "&&"]
                )
                submissions[selected["project"]] += 1
                if selected["action"] and child.returncode == 0:
                    process.channel.abort()
                    return
            process.exit(child.returncode)
        finally:
            if child.returncode is None:
                child.kill()
                await child.wait()

    try:
        image = "docker.io/library/docker@" + DIND_IMAGE.split("@", 1)[1]
        assert (await podman("image", "exists", image, check=False)).returncode == 0, (
            "Preload the pinned DinD image before acceptance"
        )
        await podman(
            "run",
            "-d",
            "--name",
            engine,
            "--privileged",
            "-e",
            "DOCKER_TLS_CERTDIR=",
            *volumes,
            image,
            "dockerd",
            "--host=unix:///var/run/docker.sock",
        )
        details = json.loads((await podman("inspect", engine)).stdout)[0]
        owned_volumes = [m["Name"] for m in details["Mounts"] if m["Type"] == "volume"]
        deadline = time.monotonic() + 60
        while (
            await podman("exec", engine, "docker", "info", timeout=10, check=False)
        ).returncode:
            assert time.monotonic() < deadline, "Owned daemon did not start"
            await asyncio.sleep(1)
        for image in (OLD_IMAGE, NEW_IMAGE):
            await docker("pull", image)
        target = json.loads(await docker("image", "inspect", NEW_IMAGE))[0]
        digest = next(
            item.split("@", 1)[1]
            for item in target["RepoDigests"]
            if item.startswith(NEW_IMAGE.rsplit(":", 1)[0] + "@")
        )
        submissions = {c["project"]: 0 for c in cases}
        before = {}
        rendered = {}
        for c in cases:
            await docker(*compose(c), "up", "-d", "--pull", "never")
            before[c["project"]] = {s: await identity(c, s) for s in ("a", "b")}
            rendered[c["project"]] = json.loads(
                await docker(*compose(c), "config", "--format", "json")
            )["services"]["a"]
        async with asyncssh.listen(
            "127.0.0.1",
            0,
            server_factory=Server,
            server_host_keys=[key],
            process_factory=command,
            sftp_factory=lambda channel: asyncssh.SFTPServer(
                channel, chroot=str(remote)
            ),
        ) as server:
            access = root / "native.json"
            access.write_text(
                json.dumps(
                    dict(
                        port=server.get_port(),
                        pin=key.export_public_key().decode().strip(),
                        password=password,
                        old=OLD_IMAGE,
                        new=NEW_IMAGE,
                        digest=digest,
                        cases=cases,
                    )
                )
            )
            access.chmod(0o600)
            yield
        for c in cases:
            prior = before[c["project"]]
            assert submissions[c["project"]] == 1, "Deployment command replayed"
            assert await identity(c, "a") == prior["a"], "Unbound container changed"
            selected = await identity(c, "b")
            assert (
                selected["Id"] != prior["b"]["Id"] and selected["Image"] == target["Id"]
            )
            args = compose(c)
            if c["strategy"] == "override" and c["action"] != "restore_files":
                args += [
                    "-f",
                    c["directory"]
                    + "/.releasetracker-"
                    + c["project"]
                    + ".override.yml",
                ]
            actual = json.loads(await docker(*args, "config", "--format", "json"))[
                "services"
            ]
            assert actual["a"] == rendered[c["project"]]
            if c["action"] == "restore_files":
                assert actual["b"]["image"] == OLD_IMAGE
                assert not (
                    remote
                    / c["directory"].lstrip("/")
                    / (".releasetracker-" + c["project"] + ".override.yml")
                ).exists()
            else:
                assert actual["b"]["image"] == NEW_IMAGE
            assert (
                await docker("exec", selected["Id"], "cat", "/etc/alpine-release")
            ).startswith("3.21.")
            assert (
                await docker("exec", prior["a"]["Id"], "cat", "/etc/alpine-release")
            ).startswith("3.20.")
            print(
                c["project"]
                + ": B is Alpine 3.21; A configuration, container ID, image ID and start time unchanged",
                flush=True,
            )
    finally:
        await podman("rm", "--force", "--time", "0", "--volumes", engine, check=False)
        assert (
            await podman("container", "exists", engine, check=False)
        ).returncode == 1, "Owned daemon cleanup failed"
        for volume in owned_volumes:
            assert (
                await podman("volume", "exists", volume, check=False)
            ).returncode == 1, "Owned volume remains: " + volume


async def go_test(root, test):
    child = await asyncio.create_subprocess_exec(
        "go",
        "test",
        "-mod=readonly",
        "./repository/sqlite",
        "-run",
        "^" + test + "$",
        "-count=1",
        "-v",
        "-timeout=5m",
        cwd=ROOT / "backend-go",
        env={
            **os.environ,
            "RT_SSH_NATIVE_DIR": str(root),
            "TMPDIR": str(root),
            "TMP": str(root),
            "TEMP": str(root),
            "GOCACHE": str(root / "go-cache"),
            "GOMODCACHE": str(root / "go-mod"),
            "GOTELEMETRY": "off",
        },
    )
    try:
        assert await asyncio.wait_for(child.wait(), 600) == 0
    finally:
        if child.returncode is None:
            child.kill()
            await child.wait()


async def run(root):
    if os.environ.get("RT_SSH_TWO_ENGINES") != "1":
        async with fixture(root):
            await go_test(root, "TestIsolatedSSHNativeDeployment")
        return
    barrier = asyncio.Barrier(2)
    left, right = root / "source", root / "override"
    left.mkdir()
    right.mkdir()
    async with fixture(left, "source", barrier), fixture(right, "override", barrier):
        await go_test(root, "TestIsolatedSSHTwoEngineDeployment")


if __name__ == "__main__":
    if os.environ.get("RT_RUN_SSH_ACCEPTANCE") != "1":
        raise SystemExit(
            "Set RT_RUN_SSH_ACCEPTANCE=1 to create a privileged, disposable DinD"
        )
    temp = None
    try:
        with tempfile.TemporaryDirectory(prefix="pi-task.", dir="/data/temp") as temp:
            asyncio.run(run(Path(temp)))
    finally:
        if temp is not None:
            assert not Path(temp).exists()
            print("SSH fixture scratch removed: " + temp, flush=True)
