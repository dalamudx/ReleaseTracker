"""Released identity function on synthetic read-only engine responses, no SSH access."""

import asyncio
import json
import shlex
from types import SimpleNamespace
from releasetracker.services.ssh_compose_ownership import runtime_identity
from releasetracker.services.ssh_transport import SSHOperationError


async def main():
    machine = "AB" * 16

    def pod(root="/var/lib/containers/storage", remote=False):
        return {"host": {"serviceIsRemote": remote}, "store": {"graphRoot": root}}

    rows = []
    for engine, info, mid in [
        ("docker", {"ID": "daemon-甲"}, ""),
        ("docker", {"ID": " x "}, ""),
        ("docker", {"ID": " "}, ""),
        ("docker", {"ID": "a" * 257}, ""),
        ("podman", {"ID": "docker"}, ""),
        ("podman", pod(), machine),
        ("docker", pod(), machine),
        ("docker", pod(remote=True), machine),
        ("podman", pod(root="relative"), machine),
        ("podman", pod(), "invalid"),
        ("podman", pod("/other"), machine),
    ]:
        calls = []

        async def run(argv):
            calls.append(shlex.join(argv))
            return SimpleNamespace(
                exit_status=0, stdout=json.dumps(info) if len(calls) == 1 else mid
            )

        try:
            want = await runtime_identity(SimpleNamespace(run=run), engine)
        except SSHOperationError:
            want = ""
        rows.append(
            dict(
                engine=engine,
                info=json.dumps(info),
                machine=mid,
                want=want,
                calls=calls,
            )
        )
    print(json.dumps(rows))


asyncio.run(main())
