"""Record materialized cache fingerprints on a synthetic released database; no adapter is opened."""

import asyncio
import json
import shutil
import subprocess
from pathlib import Path
from releasetracker.executor_scheduler import ExecutorScheduler
from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.runtime_credentials import (
    materialize_runtime_connection_credentials,
)
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    root = Path("/replay")
    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        db = await store._get_connection()
        cases = []
        for kind, credential_type in [
            ("docker", None),
            ("docker", "docker_runtime"),
            ("podman", "podman_runtime"),
            ("podman", "docker_runtime"),
            ("kubernetes", None),
            ("kubernetes", "kubernetes_runtime"),
            ("portainer", "portainer_runtime"),
            ("ssh", "ssh"),
            ("docker", "podman_runtime"),
            ("ssh", "missing"),
        ]:
            n = len(cases) + 1
            cid = None
            if credential_type == "missing":
                cid = 987654
            elif credential_type:
                label = "fixture-" + str(n)
                await store.create_credential(
                    Credential(
                        name=label,
                        type=credential_type,
                        token="" if kind == "ssh" else "fixture-token",
                        secrets={"auth_method": "password", "password": "fixture-ssh"}
                        if kind == "ssh"
                        else {
                            "nested": {"unicode": ["临时", None, True]},
                            **(
                                {"token": "fixture-explicit-token"}
                                if kind == "podman"
                                else {}
                            ),
                        },
                    )
                )
                cid = (await store.get_credential_by_name(label)).id
            cfg = {
                "docker": {"socket": "unix:///not-mounted/docker.sock"},
                "podman": {"socket": "unix:///not-mounted/podman.sock"},
                "kubernetes": {"in_cluster": cid is None, "namespace": "fixture"},
                "portainer": {
                    "base_url": "https://portainer.invalid",
                    "endpoint_id": 1,
                },
                "ssh": {"host": "host.invalid", "username": "fixture"},
            }[kind]
            inline = store._encrypt_nested_strings({"legacy": "fixture-inline-only"})
            row = await db.execute(
                "INSERT INTO runtime_connections(name,type,enabled,config,secrets,credential_id,created_at,updated_at) VALUES(?,?,1,?,?,?,'2026-01-01','2026-01-01')",
                (
                    "connection-" + str(n),
                    kind,
                    json.dumps(cfg),
                    json.dumps(inline),
                    cid,
                ),
            )
            i = row.lastrowid
            await db.commit()
            record = dict(id=i, kind=kind, credential=cid)
            conn = await store.get_runtime_connection(i)
            try:
                material = await materialize_runtime_connection_credentials(store, conn)
                record["fingerprint"] = ExecutorScheduler._runtime_adapter_cache_key(
                    None, material
                )
                assert ("legacy" in material.secrets) == (cid is None)
            except ValueError:
                assert (kind, credential_type) in [
                    ("docker", "podman_runtime"),
                    ("ssh", "missing"),
                ]
                record["issue"] = (
                    "credential_not_found"
                    if credential_type == "missing"
                    else "credential_type_mismatch"
                )
            cases.append(record)
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        (root / "cases.json").write_text(json.dumps(cases))
        print(
            f"{len(cases)} released runtime materialization cases; no network client created"
        )
    finally:
        await store.close()


asyncio.run(main())
