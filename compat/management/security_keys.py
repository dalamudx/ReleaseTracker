"""Bidirectional 1.1.19 oracle for credentials CRUD/references, Fernet ciphertexts, snapshots, and key rotation."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess
import sys

import httpx
from fastapi import FastAPI
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.models import Credential, ExecutorSnapshot, LoginRequest
from releasetracker.oidc_models import OIDCProvider
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import (
    credentials as cred_router,
    settings as settings_router,
)
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.metrics_credential import read_token, save_token
from releasetracker.services.ssh_compose_snapshot import (
    encrypt as encrypt_generic_snapshot,
    save_snapshot as save_ssh_snapshot,
    load_snapshot as load_ssh_snapshot,
)
from releasetracker.services.system_keys import (
    SystemKeyManager,
    recover_pending_encryption_key_rotation,
)
from releasetracker.storage.sqlite import SQLiteStorage


async def generate():
    root = Path("/replay")
    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        capture_output=True,
        check=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        pw = secrets.token_urlsafe(24)
        await store.update_user_password(user.id, pwd_context.hash(pw))
        _, pair = await svc.login(LoginRequest(username="admin", password=pw))

        gh_tok = "ghp_1234567890abcdef"
        ssh_pw = "ssh-pass-secret-999"
        oidc_sec = "oidc-secret-xyz"
        rc_sec = "runtime-bearer-token-77"
        metrics_tok = "metrics-scrape-token-8888888888"

        gh_id = await store.create_credential(
            Credential(
                name="gh-main", type="github", token=gh_tok, description="Main GH"
            )
        )
        ssh_id = await store.create_credential(
            Credential(
                name="ssh-prod",
                type="ssh",
                secrets={"auth_method": "password", "password": ssh_pw},
                description="Prod SSH",
            )
        )
        await store.create_runtime_connection(
            RuntimeConnectionConfig(
                name="ssh-node",
                type="ssh",
                credential_id=ssh_id,
                config={"host": "10.0.0.5", "username": "ops", "port": 22},
                secrets={"extra_token": rc_sec},
            )
        )
        await store.save_oauth_provider(
            OIDCProvider(
                name="Corp",
                slug="corp",
                issuer_url="https://idp.example.test",
                discovery_enabled=False,
                client_id="cid",
                client_secret=oidc_sec,
                authorization_url="https://idp.example.test/auth",
                token_url="https://idp.example.test/token",
                jwks_uri="https://idp.example.test/jwks",
            )
        )
        await save_token(store, metrics_tok)

        # Create a referenced executor + encrypted generic and SSH snapshots
        db = await store._get_connection()
        await db.execute(
            "INSERT INTO trackers (name, type, credential_name, enabled, created_at, updated_at) "
            "VALUES ('tr-1', 'github', 'gh-main', 1, '2026-01-01T00:00:00', '2026-01-01T00:00:00')"
        )
        cur = await db.execute(
            "INSERT INTO runtime_connections (name, type, config, created_at, updated_at) "
            "VALUES ('dk-1', 'docker', '{}', '2026-01-01T00:00:00', '2026-01-01T00:00:00')"
        )
        rc_id = cur.lastrowid
        cur = await db.execute(
            "INSERT INTO executors (name, runtime_type, runtime_connection_id, tracker_name, enabled, update_mode, target_ref, created_at, updated_at) "
            "VALUES ('ex-1', 'docker', ?, 'tr-1', 1, 'manual', '{}', '2026-01-01T00:00:00', '2026-01-01T00:00:00')",
            (rc_id,),
        )
        ex_id = cur.lastrowid
        await db.commit()

        generic_snap_payload = {
            "kind": "docker_single",
            "image": "alpine:3.20",
            "secret_env": "v1",
        }
        generic_snap_id = await store.create_executor_snapshot(
            ExecutorSnapshot(
                executor_id=ex_id,
                trigger="pre_update",
                image_at_capture="alpine:3.20",
                snapshot_data=encrypt_generic_snapshot(store, generic_snap_payload),
            )
        )
        ssh_snap_id = await save_ssh_snapshot(
            store,
            ex_id,
            None,
            payload={
                "compose_path": "/srv/app/compose.yml",
                "files": {"compose.yml": "services:\n  web: {}"},
            },
        )

        # Snapshot initial paired DB for Go replay
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        app = FastAPI()
        app.include_router(cred_router.router)
        app.include_router(settings_router.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        auth_h = {"Authorization": "Bearer " + pair.access_token}

        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="https://fixture"
        ) as client:

            async def rec(name, method, path, body=None):
                res = await client.request(method, path, headers=auth_h, json=body)
                data = res.json()
                if name == "list-creds":
                    for item in data["items"]:
                        item.pop("created_at", None)
                        item.pop("updated_at", None)
                elif name == "get-cred":
                    data.pop("created_at", None)
                    data.pop("updated_at", None)
                cases.append(
                    dict(
                        name=name,
                        method=method,
                        path=path,
                        code=res.status_code,
                        body=data,
                    )
                )
                return data

            await rec("security-keys-initial", "GET", "/api/settings/security-keys")
            await rec("list-creds", "GET", "/api/credentials?skip=0&limit=20")
            await rec("get-cred", "GET", f"/api/credentials/{ssh_id}")
            await rec("get-refs", "GET", f"/api/credentials/{ssh_id}/references")
            await rec("delete-in-use-409", "DELETE", f"/api/credentials/{ssh_id}")
            await rec(
                "update-ssh-type-blocked",
                "PUT",
                f"/api/credentials/{ssh_id}",
                {"type": "github"},
            )
            created = await rec(
                "create-docker-cred",
                "POST",
                "/api/credentials",
                {"name": "dk-temp", "type": "docker", "token": "dckr_pat_999988887777"},
            )
            await rec(
                "create-dup-400",
                "POST",
                "/api/credentials",
                {"name": "dk-temp", "type": "docker", "token": "x"},
            )
            await rec(
                "delete-unused-200", "DELETE", f"/api/credentials/{created['id']}"
            )

        (root / "cred_keys_meta.json").write_text(
            json.dumps(
                dict(
                    admin_token=pair.access_token,
                    gh_id=gh_id,
                    ssh_id=ssh_id,
                    ex_id=ex_id,
                    generic_snap_id=generic_snap_id,
                    ssh_snap_id=ssh_snap_id,
                    gh_tok=gh_tok,
                    ssh_pw=ssh_pw,
                    oidc_sec=oidc_sec,
                    rc_sec=rc_sec,
                    metrics_tok=metrics_tok,
                    cases=cases,
                )
            )
        )
    finally:
        await store.close()


async def readback():
    root = Path("/replay")
    meta = json.loads((root / "cred_keys_meta.json").read_text())
    out = json.loads((root / "cred_keys_out.json").read_text())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    assert keys.pending_encryption_key is None
    assert SystemKeyManager.fingerprint(keys.encryption_key) == out["new_enc_fp"]
    assert SystemKeyManager.fingerprint(keys.jwt_secret) == out["new_jwt_fp"]

    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        inv = await store.get_encryption_key_inventory()
        assert inv["undecryptable_count"] == 0, inv

        gh = await store.get_credential(meta["gh_id"])
        assert gh is not None and gh.token == meta["gh_tok"]
        ssh_cred = await store.get_credential(meta["ssh_id"])
        assert ssh_cred is not None and ssh_cred.secrets["password"] == meta["ssh_pw"]
        go_cred = await store.get_credential_by_name("go-created")
        assert go_cred is not None and go_cred.token == out["go_cred_token"]

        prov = await store.get_oauth_provider("corp")
        assert prov is not None and prov.client_secret == meta["oidc_sec"]
        configured, mtok = await read_token(store)
        assert configured and mtok == meta["metrics_tok"]
        ssh_snap = await load_ssh_snapshot(store, meta["ex_id"], meta["ssh_snap_id"])
        assert ssh_snap["compose_path"] == "/srv/app/compose.yml"

        # Also test that 1.1.19 can recover an interrupted rotation staged by Go
        staged_dir = root / "interrupted_for_py"
        shutil.copyfile(staged_dir / "releases.db", database_path())
        shutil.copyfile(staged_dir / "system-secrets.json", system_secrets_path())
    finally:
        await store.close()

    keys2 = SystemKeyManager(system_secrets_path())
    await keys2.initialize()
    assert keys2.pending_encryption_key is not None
    store2 = SQLiteStorage(str(database_path()), keys2)
    try:
        await store2.initialize()
        recovered = await recover_pending_encryption_key_rotation(store2, keys2)
        assert recovered is True
        assert keys2.pending_encryption_key is None
        inv2 = await store2.get_encryption_key_inventory()
        assert inv2["undecryptable_count"] == 0
        gh2 = await store2.get_credential(meta["gh_id"])
        assert gh2 is not None and gh2.token == meta["gh_tok"]
    finally:
        await store2.close()


asyncio.run(readback() if sys.argv[1:] == ["readback"] else generate())
