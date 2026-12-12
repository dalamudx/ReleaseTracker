"""Capture the released SSH readiness baseline using synthetic native records only."""

import asyncio
import json
from contextlib import asynccontextmanager
from types import SimpleNamespace as NS
from unittest.mock import AsyncMock, patch
from releasetracker.services import ssh_compose_deploy as deploy
from releasetracker.services import ssh_compose_ownership as ownership
from releasetracker.services import ssh_transport as transport
from releasetracker.services.deployment_readiness_probes import _capture_ssh
from releasetracker.services.ssh_compose_plan import SSHComposeTarget


@asynccontextmanager
async def scope(v):
    yield v


async def case(mode):
    target = SSHComposeTarget(
        project="owned",
        working_dir="/owned",
        config_files=["compose.yml"],
        tool="docker_compose",
        write_strategy="source",
    )
    rendered = {
        "services": {
            "b": {"image": "nginx:1", "deploy": {"replicas": 2}},
            "a": {"image": "unbound:1"},
        }
    }
    if mode == "scale":
        rendered["services"]["b"]["scale"] = 1
    rows = {}
    for n in (1, 2):
        cid = f"{n:064x}"
        config = {
            "Image": "nginx:1",
            "Labels": {
                "com.docker.compose.project": "owned",
                "com.docker.compose.service": "b",
            },
            "Healthcheck": {"Test": ["CMD", "private-command"]},
            "Env": ["PRIVATE=secret"],
        }
        state = {
            "Running": True,
            "Status": "running",
            "Dead": False,
            "Error": "private-error",
            "Health": {"Status": "healthy", "Log": ["private-log"]},
        }
        if mode == "healthcheck":
            state["Healthcheck"] = state.pop("Health")
        if mode == "missing-state":
            state = {}
        if mode == "no-health":
            state.pop("Health")
            config["Healthcheck"] = {"Test": ["NONE"]}
        if mode == "starting":
            state["Health"]["Status"] = "starting"
        rows[cid] = {
            "Id": cid,
            "Image": "sha256:" + "a" * 64,
            "Config": config,
            "State": state,
            "RestartCount": n,
        }
        if mode == "missing-restarts":
            rows[cid].pop("RestartCount")
    if mode == "empty":
        rows = {}
    session = NS(sftp=lambda: scope(None))
    store = NS(get_runtime_connection=AsyncMock(return_value=NS()))
    executor = NS(
        runtime_connection_id=1,
        target_ref=target.model_dump(),
        service_bindings=[NS(service="b")],
    )

    async def command(s, args, t):
        assert s is session and t.project == "owned"
        if args[1] == "ps":
            assert "label=com.docker.compose.service=b" in args
            return "\n".join(reversed(rows))
        assert args[1] == "inspect" and args[-1] in rows
        return json.dumps([rows[args[-1]]])

    with (
        patch.object(transport, "open_ssh_session", lambda *_: scope(session)),
        patch.object(ownership, "verify_session", AsyncMock()),
        patch.object(
            deploy,
            "read_state",
            AsyncMock(return_value=(None, None, rendered, None, None)),
        ),
        patch.object(deploy, "_command", command),
    ):
        result = await _capture_ssh(store, executor)
    wire = json.dumps(result)
    assert "private-" not in wire and "PRIVATE" not in wire and "unbound" not in wire
    return dict(mode=mode, rendered=rendered, names=["b"], rows=rows, want=result)


async def main():
    print(
        json.dumps(
            [
                await case(m)
                for m in (
                    "health",
                    "healthcheck",
                    "missing-state",
                    "no-health",
                    "starting",
                    "missing-restarts",
                    "scale",
                    "empty",
                )
            ]
        )
    )


asyncio.run(main())
