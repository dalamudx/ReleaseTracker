"""Two ephemeral loopback SSH servers: no shell, no existing user, no filesystem or agent forwarding. The proxy may route only to the one fixture target."""

import asyncio
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import tempfile
import asyncssh
from apply_probe import probe as deployment_probe, setup as setup_deployment_probe

ROOT = Path(__file__).resolve().parents[2] / "backend"


class Server(asyncssh.SSHServer):
    def __init__(self, password, public, target=0):
        self.password = password
        self.public = public
        self.target = target

    def begin_auth(self, username):
        return True

    def password_auth_supported(self):
        return True

    def public_key_auth_supported(self):
        return True

    def validate_password(self, username, password):
        return username == "fixture" and password == self.password

    def validate_public_key(self, username, key):
        return username == "fixture" and key == self.public

    def connection_requested(self, dest_host, dest_port, orig_host, orig_port):
        return (
            self.target != 0 and dest_host == "127.0.0.1" and dest_port == self.target
        )


async def fixture_render(root, project):
    proc = await asyncio.create_subprocess_exec(
        "docker-compose",
        "--project-name",
        project,
        "-f",
        str(root / "owned" / "compose.yml"),
        "config",
        "--format",
        "json",
        cwd=root / "owned",
        env={
            "PATH": os.environ["PATH"],
            "HOME": str(root),
            "TMPDIR": str(root),
            "RT_LABEL": "private-render-value",
            "DOCKER_HOST": "unix://" + str(root / "absent.sock"),
        },
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.DEVNULL,
    )
    out, _ = await proc.communicate()
    assert proc.returncode == 0
    return out.decode()


async def readonly_probe(process, root):
    if await deployment_probe(process, root):
        return
    if process.command.startswith("cd '/mutation-fixture' && "):
        args = shlex.split(process.command.split(" && ", 1)[1])
        assert len(args) == 2 and args[0] == "fixture-write"
        mode = args[1]
        assert mode in ("ok", "failed", "uncertain", "timeout", "slow")
        counts_path = root / "write-counts.json"
        counts = json.loads(counts_path.read_text()) if counts_path.exists() else {}
        counts[mode] = counts.get(mode, 0) + 1
        counts_path.write_text(json.dumps(counts))
        if mode == "slow":
            await asyncio.sleep(1.2)
        if mode == "timeout":
            await asyncio.sleep(5)
        elif mode == "uncertain":
            process.channel.get_connection().abort()
            return
        process.stdout.write("fixture-private-stdout\n")
        process.stderr.write("fixture-private-stderr\n")
        process.exit(7 if mode == "failed" else 0)
        return
    prefix = "cd '/fileonly' && "
    if process.command.startswith(prefix):
        argv = shlex.split(process.command[len(prefix) :])
        if argv[:4] == ["docker", "compose", "--project-name", "fileonly"] and argv[
            -1:
        ] == ["config"]:
            directory = root / "fileonly"
            cmd = [
                "docker-compose",
                "--project-name",
                "fileonly",
                "--project-directory",
                str(directory),
            ]
            lock = (
                ".releasetracker-"
                + hashlib.sha256(b"/fileonly\0fileonly").hexdigest()[:20]
                + ".lock"
            )
            allowed = {
                "/fileonly/forward.yml",
                "/fileonly/.releasetracker-fileonly.override.yml",
            }
            flags = argv[4:-1]
            assert len(flags) % 2 == 0 and len(flags) <= 6
            for flag, name in zip(flags[::2], flags[1::2], strict=True):
                if flag == "--project-directory" and name == "/fileonly":
                    continue
                assert flag == "-f" and (
                    name in allowed
                    or re.fullmatch(
                        "/fileonly/" + re.escape(lock) + r"/\.stage-[a-f0-9]{32}", name
                    )
                )
                cmd.extend(["-f", str(root / name.lstrip("/"))])
            proc = await asyncio.create_subprocess_exec(
                *cmd,
                "config",
                "--format",
                "json",
                cwd=directory,
                env={
                    "PATH": os.environ["PATH"],
                    "TMPDIR": str(root),
                    "HOME": str(root),
                    "DOCKER_HOST": "unix://" + str(root / "absent.sock"),
                },
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.DEVNULL,
            )
            out, _ = await proc.communicate()
            process.stdout.write(out.decode())
            process.exit(proc.returncode)
            return
    lock_name = (
        ".releasetracker-"
        + hashlib.sha256(b"/fileonly\0fresh").hexdigest()[:20]
        + ".lock"
    )
    if process.command == f"mkdir -m 700 -- '/fileonly/{lock_name}'":
        try:
            (root / "fileonly" / lock_name).mkdir(mode=0o700)
        except FileExistsError:
            process.exit(1)
        else:
            process.exit(0)
        return
    replies = {
        "docker compose version": "v2.0",
        "docker info": "{}",
        "docker ps --all --no-trunc --filter label=com.docker.compose.project --format '{{.ID}}'": "1"
        * 64,
        "docker ps --all --no-trunc --filter label=io.podman.compose.project --format '{{.ID}}'": "",
        "docker inspect --format '{{json .Config.Labels}}' " + "1" * 64: json.dumps(
            {
                "com.docker.compose.project": "bound",
                "com.docker.compose.service": "b",
                "com.docker.compose.project.working_dir": "/linked",
                "com.docker.compose.project.config_files": "bound.yml",
            }
        ),
        "docker info --format '{{json .}}'": json.dumps({"ID": "isolated-daemon"}),
        "podman info --format '{{json .}}'": json.dumps(
            {
                "host": {"serviceIsRemote": False},
                "store": {"graphRoot": "/fixture/storage"},
            }
        ),
        "cat /etc/machine-id": "d" * 32,
        "cd '/real' && env -0": "KEEP=private-synthetic-value\0",
        "cd '/real' && 'docker' 'compose' '--project-name' 'bound' '-f' '/linked/bound.yml' 'config'": "services: {a: {image: 'nginx:1'}, b: {image: 'nginx:1', environment: {KEEP: 'private-synthetic-value'}}}\n",
    }
    if (root / "owned").is_dir():
        replies["docker inspect --format '{{json .Config.Labels}}' " + "1" * 64] = (
            json.dumps(
                {
                    "com.docker.compose.project": "rt-owned-0",
                    "com.docker.compose.service": "web",
                    "com.docker.compose.project.working_dir": "/owned",
                    "com.docker.compose.project.config_files": "compose.yml",
                }
            )
        )
    if process.command.startswith("cd '/reconcile' && "):
        prefix = "cd '/reconcile' && "
        cid = "3" * 64
        image = "sha256:" + "2" * 64
        replies[prefix + "env -0"] = ""
        replies[
            prefix
            + "'docker' 'compose' '--project-name' 'reconcile' '-f' '/reconcile/compose.yml' '-f' '/reconcile/.releasetracker-reconcile.override.yml' 'config'"
        ] = "services: {web: {image: nginx:2}}"
        replies[
            prefix + "'docker' 'image' 'inspect' '--format' '{{.Id}}' 'nginx:2'"
        ] = image
        replies[
            prefix
            + "'docker' 'compose' '--project-name' 'reconcile' '-f' '/reconcile/compose.yml' 'config'"
        ] = (
            (root / "reconcile" / "compose.yml").read_text()
            if (root / "reconcile").is_dir()
            else ""
        )
        replies[
            prefix + "'docker' 'image' 'inspect' '--format' '{{.Id}}' 'nginx:1'"
        ] = "sha256:" + "1" * 64
        if (root.parent / "operator-reconciled").exists():
            image = "sha256:" + "1" * 64
        for label in ("com.docker.compose.project", "io.podman.compose.project"):
            replies[
                prefix
                + f"'docker' 'ps' '--all' '--no-trunc' '--filter' 'label={label}=reconcile' '--filter' 'label=com.docker.compose.service=web' '--format' '{{{{.ID}}}}'"
            ] = cid if label.startswith("com.") else ""
        replies[prefix + f"'docker' 'inspect' '{cid}'"] = json.dumps(
            [
                dict(
                    Id=cid,
                    Image=image,
                    State=dict(Running=True, Status="running"),
                    Config=dict(
                        Labels={
                            "com.docker.compose.project": "reconcile",
                            "com.docker.compose.service": "web",
                        }
                    ),
                )
            ]
        )
    for n in (0, 1):
        project = f"rt-owned-{n}"
        prefix = "cd '/owned' && 'docker' "
        for m, svc in enumerate(("web", "proxy")):
            cid = f"{1 + 2 * n + m:064x}"
            img = "sha256:" + ("a" if m == 0 else "b") * 64
            for label in ("com.docker.compose.project", "io.podman.compose.project"):
                replies[
                    prefix
                    + f"'ps' '--all' '--no-trunc' '--filter' 'label={label}={project}' '--filter' 'label=com.docker.compose.service={svc}' '--format' '{{{{.ID}}}}'"
                ] = cid if label.startswith("com.") else ""
            replies[prefix + f"'inspect' '{cid}'"] = json.dumps(
                [
                    {
                        "Id": cid,
                        "Image": img,
                        "State": {"Running": True, "Status": "running"},
                        "Config": {
                            "Labels": {
                                "com.docker.compose.project": project,
                                "com.docker.compose.service": svc,
                            }
                        },
                    }
                ]
            )
            repo = "registry.test:5443/team/web" if m == 0 else "edge.test/proxy"
            replies[prefix + f"'image' 'inspect' '{img}'"] = json.dumps(
                [
                    {
                        "Id": img,
                        "RepoTags": [repo + ":1.0"],
                        "RepoDigests": [repo + "@sha256:" + "1" * 64],
                    }
                ]
            )
    if process.command == "cd '/owned' && env -0":
        process.stdout.write("RT_LABEL=private-render-value\0")
        process.exit(0)
        return
    commands = {
        f"cd '/owned' && 'docker' 'compose' '--project-name' '{name}' '-f' '/owned/compose.yml' 'config'": name
        for name in ("rt-owned-0", "rt-owned-1")
    }
    if project := commands.get(process.command):
        process.stdout.write(await fixture_render(root, project))
        process.exit(0)
        return
    if process.command not in replies:
        process.exit(1)
        return
    process.stdout.write(replies[process.command])
    process.exit(0)


async def main():
    os.umask(0o077)
    target, jump, user = [
        asyncssh.generate_private_key("ssh-ed25519") for _ in range(3)
    ]
    public = user.convert_to_public()
    async with asyncssh.listen(
        "127.0.0.1",
        0,
        server_factory=lambda: Server("target-only", public),
        server_host_keys=[target],
        sftp_factory=lambda chan: asyncssh.SFTPServer(chan, chroot=str(root)),
        process_factory=lambda process: readonly_probe(process, root),
        config=None,
    ) as t:
        async with asyncssh.listen(
            "127.0.0.1",
            0,
            server_factory=lambda: Server("jump-only", public, t.get_port()),
            server_host_keys=[jump],
            config=None,
        ) as j:
            with tempfile.TemporaryDirectory(
                prefix="pi-task.", dir="/data/temp"
            ) as tmp:
                root = Path(tmp, "sftp")
                root.mkdir()
                setup_deployment_probe(root)
                (root / "real").mkdir()
                (root / "linked").symlink_to("real", target_is_directory=True)
                (root / "ordinary").write_text("fixture")
                (root / "real" / "compose.yml").write_bytes(b"services: {}\r\n")
                (root / "real" / "bound.yml").write_text(
                    "services: {a: {image: 'nginx:1'}, b: {image: 'nginx:1'}}\n"
                )
                lock = (
                    root
                    / "real"
                    / (
                        ".releasetracker-"
                        + hashlib.sha256(b"/real\0bound").hexdigest()[:20]
                        + ".lock"
                    )
                )
                lock.mkdir()
                (lock / "owner").write_text("a" * 32)
                (root / "real" / ".releasetracker-bound.override.yml").write_text(
                    'services: {b: {image: "nginx:2"}}\n'
                )
                fileonly = root / "fileonly"
                fileonly.mkdir()
                src = fileonly / "compose.yml"
                src.write_bytes(
                    "# précédent\r\nservices: {b: {image: 'nginx:2'}}\r\n".encode()
                )
                src.chmod(0o640)
                (fileonly / ".releasetracker-fileonly.override.yml").write_text(
                    "services: {b: {image: nginx:2}}\n"
                )
                rlock = fileonly / (
                    ".releasetracker-"
                    + hashlib.sha256(b"/fileonly\0fileonly").hexdigest()[:20]
                    + ".lock"
                )
                rlock.mkdir(mode=0o700)
                (rlock / "owner").write_text("d" * 32)
                (root / "real" / "private.env").write_text("fixture-only")
                (root / "real" / "bad.env").symlink_to("private.env")
                (root / "real" / "large.env").write_bytes(b"x" * (1024 * 1024 + 1))
                (root / "real" / "bad-utf8.env").write_bytes(b"\xff")
                (root / "real" / "subdir").symlink_to(
                    "/fixture-elsewhere", target_is_directory=True
                )
                (root / "fixture-elsewhere").mkdir()
                (root / "fixture-elsewhere" / "peer").write_text("unrelated")
                fixture = {
                    "target": t.get_port(),
                    "jump": j.get_port(),
                    "targetPin": target.export_public_key().decode(),
                    "jumpPin": jump.export_public_key().decode(),
                    "key": user.export_private_key(
                        passphrase="synthetic-passphrase"
                    ).decode(),
                }
                path = Path(tmp, "access.json")
                path.write_text(json.dumps(fixture))
                proc = await asyncio.create_subprocess_exec(
                    "go",
                    "test",
                    "-mod=readonly",
                    "./internal/adapter/sshruntime",
                    "./repository/sqlite",
                    "-run",
                    "^Test(IsolatedHandshake|IsolatedWriteCommand|IsolatedDeploymentApply|LiveSSHProjectOwner|OwnedFileRestore)$",
                    "-v",
                    "-count=1",
                    cwd=ROOT,
                    env={
                        **os.environ,
                        "RT_SSH_HANDSHAKE": str(path),
                        "TMPDIR": tmp,
                        "TMP": tmp,
                        "TEMP": tmp,
                    },
                )
                assert await proc.wait() == 0
                assert json.loads((root / "write-counts.json").read_text()) == {
                    "ok": 1,
                    "failed": 1,
                    "uncertain": 1,
                    "timeout": 1,
                    "slow": 1,
                }
                if os.environ.get("RT_SSH_TASK_LIVE") == "1":
                    owned = root / "owned"
                    owned.mkdir()
                    doc = (
                        "services:\n  web: {image: registry.test:5443/team/web:v0}\n  proxy: {image: edge.test/proxy@sha256:"
                        + ("0" * 64)
                        + '}\n  unbound: {image: edge.test/proxy:peer, environment: {MARK: "${RT_LABEL}"}}\n'
                    )
                    (owned / "compose.yml").write_text(doc)
                    r = root / "reconcile"
                    r.mkdir()
                    (r / "compose.yml").write_text(
                        'services: {web: {image: "nginx:1"}}\n'
                    )
                    (r / ".releasetracker-reconcile.override.yml").write_text(
                        'services: {web: {image: "nginx:2"}}\n'
                    )
                    lock = r / (
                        ".releasetracker-"
                        + hashlib.sha256(b"/reconcile\0reconcile").hexdigest()[:20]
                        + ".lock"
                    )
                    lock.mkdir()
                    (lock / "owner").write_text("c" * 32)

                    def state():
                        return {
                            str(p.relative_to(r)): p.read_bytes()
                            if p.is_file()
                            else None
                            for p in r.rglob("*")
                        }

                    original = state()
                    peer = Path(tmp, "ssh-peer.json")
                    peer.write_text(
                        json.dumps(
                            {
                                "doc": doc,
                                "renders": {
                                    n: json.loads(await fixture_render(root, n))
                                    for n in ("rt-owned-0", "rt-owned-1")
                                },
                                "port": t.get_port(),
                                "pin": target.export_public_key().decode().strip(),
                            }
                        )
                    )
                    proc = await asyncio.create_subprocess_exec(
                        "bash",
                        "compat/run-oracle.sh",
                        "workload-snapshot",
                        cwd=ROOT.parent,
                        env={**os.environ, "RT_SSH_QUEUE_PEER": str(peer)},
                    )
                    assert await proc.wait() == 0
                    assert (owned / "compose.yml").read_text() == doc and list(
                        owned.iterdir()
                    ) == [owned / "compose.yml"]
                    assert state() == {"compose.yml": original["compose.yml"]}


asyncio.run(main())
