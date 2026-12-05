"""Exercise released admin save/discover routes against a private TLS namespace server."""

import asyncio
import base64
import json
import secrets
import ssl
import subprocess
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
import httpx
from fastapi import FastAPI
from releasetracker.models import LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import credentials, runtime_connections
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage

ROOT = Path("/replay")
NAMES = ["zeta", "alpha", "alpha"]
calls = []


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        assert self.path == "/prefix/api/v1/namespaces"
        token = self.headers.get("Authorization")
        allowed = token in ("Bearer fixture-a", "Bearer fixture-b")
        calls.append(token)
        self.send_response(200 if allowed else 403)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(
            json.dumps(
                {"items": [{"metadata": {"name": x}} for x in NAMES]}
                if allowed
                else {"message": "fixture denial"}
            ).encode()
        )


async def main():
    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        check=True,
        capture_output=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    crt = ROOT / "ca.pem"
    key = ROOT / "temporary.key"
    from datetime import datetime, timedelta, timezone
    import ipaddress
    from cryptography import x509
    from cryptography.hazmat.primitives import hashes, serialization
    from cryptography.hazmat.primitives.asymmetric import rsa

    k = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    dn = x509.Name([x509.NameAttribute(x509.NameOID.COMMON_NAME, "fixture-ca")])
    now = datetime.now(timezone.utc)
    c = (
        x509.CertificateBuilder()
        .subject_name(dn)
        .issuer_name(dn)
        .public_key(k.public_key())
        .serial_number(x509.random_serial_number())
        .not_valid_before(now - timedelta(minutes=1))
        .not_valid_after(now + timedelta(days=1))
        .add_extension(x509.BasicConstraints(ca=True, path_length=None), critical=True)
        .add_extension(
            x509.SubjectAlternativeName(
                [x509.IPAddress(ipaddress.ip_address("127.0.0.1"))]
            ),
            critical=False,
        )
        .sign(k, hashes.SHA256())
    )
    crt.write_bytes(c.public_bytes(serialization.Encoding.PEM))
    key.write_bytes(
        k.private_bytes(
            serialization.Encoding.PEM,
            serialization.PrivateFormat.PKCS8,
            serialization.NoEncryption(),
        )
    )
    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(crt, key)
    server.socket = ctx.wrap_socket(server.socket, server_side=True)
    thread = Thread(target=server.serve_forever, daemon=True)
    thread.start()
    results = []
    try:
        await store.initialize()
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        password = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(password))
        _, token = await auth.login(LoginRequest(username="admin", password=password))
        app = FastAPI()
        app.include_router(credentials.router)
        app.include_router(runtime_connections.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app),
            base_url="http://fixture.invalid",
            headers={"Authorization": "Bearer " + token.access_token},
        ) as client:
            for label, selection, marker in [
                ("default", None, "a"),
                ("override", "b", "b"),
                ("denied", "denied", "denied"),
                ("mounted-ca", None, "a"),
            ]:
                server_url = "https://127.0.0.1:" + str(server.server_port) + "/prefix"
                ca = (
                    {"certificate-authority": str(crt)}
                    if label == "mounted-ca"
                    else {
                        "certificate-authority-data": base64.b64encode(
                            crt.read_bytes()
                        ).decode()
                    }
                )
                config = {
                    "apiVersion": "v1",
                    "kind": "Config",
                    "current-context": "a",
                    "clusters": [
                        {"name": "local", "cluster": {"server": server_url, **ca}}
                    ],
                    "contexts": [
                        {"name": x, "context": {"cluster": "local", "user": x}}
                        for x in ("a", "b", "denied")
                    ],
                    "users": [
                        {"name": x, "user": {"token": "fixture-" + x}}
                        for x in ("a", "b", "denied")
                    ],
                }
                r = await client.post(
                    "/api/credentials",
                    json={
                        "name": "key-" + label,
                        "type": "kubernetes_runtime",
                        "secrets": {"kubeconfig": json.dumps(config)},
                    },
                )
                assert r.status_code == 200, r.status_code
                cid = r.json()["id"]
                r = await client.post(
                    "/api/runtime-connections",
                    json={
                        "name": label,
                        "type": "kubernetes",
                        "config": {"context": selection} if selection else {},
                        "credential_id": cid,
                    },
                )
                assert r.status_code == 200, r.status_code
                before = len(calls)
                r = await client.post(
                    "/api/runtime-connections/discover-kubernetes-namespaces",
                    json={"id": r.json()["id"]},
                )
                assert calls[before:] == ["Bearer fixture-" + marker], (
                    label,
                    len(calls) - before,
                )
                assert r.status_code == (400 if label == "denied" else 200), (
                    label,
                    r.status_code,
                )
                results.append(
                    {
                        "label": label,
                        "items": r.json().get("items"),
                        "status": r.status_code,
                    }
                )
        (ROOT / "kube.json").write_text(json.dumps(results))
        print(
            f"{len(results)} saved credentials and connections discovered through released admin API"
        )
    finally:
        server.shutdown()
        server.server_close()
        thread.join()
        await store.close()
        key.unlink()
        crt.unlink()


asyncio.run(main())
