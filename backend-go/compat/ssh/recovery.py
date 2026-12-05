"""Release recovery branches, with private in-memory files and synthetic native verification. No host or real runtime is opened."""

import asyncio
import hashlib
import json
import os
from pathlib import Path
from releasetracker.services import ssh_compose_deploy as deploy
from contextlib import asynccontextmanager, nullcontext
from types import SimpleNamespace as NS
from unittest.mock import AsyncMock, patch
import asyncssh
from releasetracker.services import (
    ssh_compose_recovery as mod,
    ssh_compose_ownership as own,
)
from releasetracker.services.ssh_compose_plan import SSHComposeTarget, fingerprint
from releasetracker.services.ssh_transport import SSHOperationError


@asynccontextmanager
async def scope(value):
    yield value


async def replay():
    record = json.loads(Path("/reconcile.json").read_text())
    assert len({record["historical"], record["checked"], record["local"]}) == 3
    result = await run("unreverted", "verify_and_unlock", record)
    assert (
        result["result"]
        == {"status": "verified", "lock_retained": False, "containers_restored": False}
        and result["runtime_checked"]
    )
    print(
        "1.1.19 explicitly verified and unlocked against current local image C; previous A and checked B both differ; no container restored"
    )


async def run(label, action, record=None):
    target = SSHComposeTarget(
        project=record["project"] if record else "rt",
        write_strategy="override" if label.startswith("override-") else "source",
        working_dir="/owned",
        config_files=["compose.yml"],
        tool="docker_compose",
    )
    conn = NS(
        id=4,
        enabled=True,
        config={"host": "fixture", "host_key": "pin", "username": "fixture"},
    )
    executor = NS(id=8, target_ref=target.model_dump(), runtime_connection_id=4)
    store = NS(
        get_runtime_connection=AsyncMock(return_value=conn),
        set_executor_snapshot_locked=AsyncMock(),
    )
    path = "/owned/compose.yml"
    env = "/owned/.env"
    old = 'services: {b: {image: "fixture:1"}}\r\n'
    new = old.replace("fixture:1", "fixture:2")
    token = "a" * 32
    lock = (
        "/owned/.releasetracker-"
        + hashlib.sha256(
            (target.working_dir + "\0" + target.project).encode()
        ).hexdigest()[:20]
        + ".lock"
    )
    saved = {path: fingerprint(old), env: None}
    files = {path: new, env: None}
    changes = [dict(path=path, before=old, after_sha256=fingerprint(new))]
    if record:
        old = new = record["compose"]
        saved[path] = fingerprint(old)
        files[path] = old
        changes = []
    if target.write_strategy == "override":
        saved[target.override_file] = None
        files[path] = old
        files[target.override_file] = new
        changes = [
            dict(path=target.override_file, before=None, after_sha256=fingerprint(new))
        ]
        if label == "override-removed":
            files[target.override_file] = None
        if label == "override-edited":
            files[target.override_file] = "external changes"
    owner = token
    present = True
    native = True
    if label == "already-restored":
        files[path] = old
    if label == "edited":
        files[path] = "unrelated edit"
    if label == "new-env":
        files[env] = ""
    if label == "wrong-lock":
        owner = "b" * 32
    if label == "lock-absent":
        owner = None
        present = False
    if label == "empty-lock":
        owner = None
    if label == "runtime-mismatch":
        native = False
    payload = dict(
        target=target.model_dump(),
        connection_id=4,
        connection_identity={
            k: conn.config.get(k)
            for k in ("host", "port", "username", "host_key", "proxy_connection_id")
        },
        lock_path=lock,
        lock_token=token,
        inputs=saved,
        changes=changes,
        previous_images={"b": "fixture:1"},
    )
    initial = dict(files)
    events = []

    async def read(session, fs, p, optional=False):
        return owner if p == lock + "/owner" else files.get(p)

    async def stage(session, fs, p, before, current):
        assert p == path and current == files[p]
        events.append("stage")
        return p + ".tmp"

    async def rename(src, dst):
        assert src == path + ".tmp" and dst == path
        files[path] = old
        events.append("replace")

    async def lstat(p):
        if not present:
            raise asyncssh.SFTPNoSuchFile("fixture")
        return NS()

    async def remove(p):
        if p == lock + "/owner":
            return
        assert p == target.override_file and action == "restore_files"
        events.append("remove-override")
        files[p] = None

    fs = NS(posix_rename=rename, remove=remove, rmdir=AsyncMock(), lstat=lstat)
    session = NS(
        sftp=lambda: scope(fs),
        policy=NS(read_timeout_seconds=1, write_timeout_seconds=1),
    )
    rendered = {
        "services": {"b": {"image": "fixture:2" if files[path] == new else "fixture:1"}}
    }
    verify = AsyncMock(return_value=native)
    if record:
        # Read responses are from the dedicated DinD, not the release container's host. Use the actual release verification function.
        rendered = {"services": {"selected": {"image": record["alias"]}}}
        payload["previous_images"] = {"selected": record["alias"]}

        async def command(session, argv, target):
            if argv[1:3] == ["image", "inspect"]:
                assert argv[3:] == [record["alias"]]
                return json.dumps([{"Id": record["local"]}])
            if argv[1] == "ps":
                assert "label=com.docker.compose.service=selected" in argv
                for label, reply in record["listings"].items():
                    if "label=" + label + "=" + record["project"] in argv:
                        return reply
                raise AssertionError("unexpected project filter")
            assert argv[1:] == ["inspect", record["container"]["Id"]]
            return json.dumps([record["container"]])

        verify = AsyncMock(wraps=deploy.verify_running)
    result = None
    reason = None
    with (
        patch.object(mod, "load_snapshot", AsyncMock(return_value=payload)),
        patch.object(mod, "open_ssh_session", lambda *_: scope(session)),
        patch.object(own, "verify_session", AsyncMock()),
        patch.object(mod, "read_project_file", read),
        patch.object(mod, "_write_staged", stage),
        patch.object(
            mod, "read_state", AsyncMock(return_value=({}, [], rendered, {}, None))
        ),
        patch.object(
            mod,
            "_image_id",
            deploy._image_id if record else AsyncMock(return_value="fixture-id"),
        ),
        patch.object(mod, "verify_running", verify),
        patch.object(deploy, "_command", command) if record else nullcontext(),
    ):
        try:
            result = await mod.recover_project(store, executor, 7, action)
        except SSHOperationError as e:
            reason = e.reason
    assert result is None or result["containers_restored"] is False
    assert (store.set_executor_snapshot_locked.await_count == 1) == bool(
        result and result["status"] == "verified"
    )
    if events == ["remove-override"]:
        assert files == {**initial, target.override_file: None}
    else:
        assert files == initial or (
            events == ["stage", "replace"] and files[path] == old
        )
    return dict(
        label=label,
        action=action,
        saved=saved,
        changes=changes,
        live=initial,
        token=owner,
        lock_present=present,
        native=native,
        result=result,
        reason=reason,
        replaced=bool(events),
        strategy=target.write_strategy,
        runtime_checked=verify.await_count > 0,
    )


async def main():
    rows = [
        await run(label, action)
        for action in ("restore_files", "verify_and_unlock")
        for label in (
            "unreverted",
            "already-restored",
            "edited",
            "new-env",
            "wrong-lock",
            "lock-absent",
            "empty-lock",
            "runtime-mismatch",
            "override-created",
            "override-removed",
            "override-edited",
        )
    ]
    print(json.dumps(rows))


asyncio.run(replay() if os.getenv("RT_SSH_RECONCILE_REPLAY") == "1" else main())
