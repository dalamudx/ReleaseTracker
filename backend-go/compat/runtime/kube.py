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
from releasetracker.routers import credentials, executors, runtime_connections
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage

ROOT = Path("/replay")
NAMES = ["zeta", "alpha", "alpha"]
calls = []


async def target_cases(client, credential):
    from unittest.mock import patch
    from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter

    docs = [
        {
            "kind": "Deployment",
            "name": "ordinary",
            "containers": [
                {"name": "web", "image": "app:1"},
                {"name": "side", "image": "app:1"},
            ],
        },
        {
            "kind": "Deployment",
            "name": "single",
            "containers": [
                {"name": "main", "image": "test:2"},
                {"name": "", "image": "ignored"},
            ],
        },
        {
            "kind": "StatefulSet",
            "name": "db",
            "labels": {
                "app.kubernetes.io/managed-by": "Helm",
                "helm.sh/chart": "fixture-chart-1.2.3",
            },
            "annotations": {"meta.helm.sh/release-name": "unit"},
        },
        {
            "kind": "DaemonSet",
            "name": "agent",
            "labels": {
                "app.kubernetes.io/managed-by": "Helm",
                "app.kubernetes.io/version": "2",
            },
            "annotations": {"meta.helm.sh/release-name": "unit"},
        },
        {"kind": "DaemonSet", "name": "empty", "containers": []},
    ]
    rows = []
    for label, config, requested, expected in [
        ("single", {"namespace": "alpha"}, None, 200),
        ("multi", {"namespaces": ["alpha", "zeta"]}, None, 400),
        (
            "selected",
            {"namespace": "ignored", "namespaces": ["alpha", "zeta"]},
            " zeta ",
            200,
        ),
        ("outside", {"namespace": "alpha"}, "elsewhere", 400),
        ("none", {}, None, 400),
        ("blank", {"namespace": "alpha"}, "  ", 200),
        ("empty-query", {"namespace": "alpha"}, "", 422),
    ]:
        saved = await client.post(
            "/api/runtime-connections",
            json={
                "name": "target-" + label,
                "type": "kubernetes",
                "credential_id": credential,
                "config": config,
            },
        )
        assert saved.status_code == 200, (label, saved.status_code)
        cid = saved.json()["id"]
        reads = []

        def workloads(_adapter, _apps, ns):
            reads.append(ns)
            return docs

        metadata = (
            {
                "chart_name": "observed-chart",
                "chart_version": "4.5.6",
                "app_version": "7",
            }
            if label == "selected"
            else {}
        )
        with (
            patch.object(
                KubernetesRuntimeAdapter, "_get_apps_api", return_value=object()
            ),
            patch.object(KubernetesRuntimeAdapter, "_list_workloads", workloads),
            patch.object(
                KubernetesRuntimeAdapter,
                "_get_helm_release_chart_metadata",
                return_value=metadata,
            ),
        ):
            res = await client.get(
                f"/api/executors/runtime-connections/{cid}/targets",
                params={"namespace": requested} if requested is not None else {},
            )
        assert res.status_code == expected, (label, res.status_code, res.text)
        assert len(reads) == (expected == 200)
        if expected == 200:
            assert res.json()["total"] == 3
        rows.append(
            dict(
                label=label,
                config=config,
                namespace=requested,
                id=cid,
                status=res.status_code,
                body=res.json(),
                reads=reads,
                metadata=metadata,
            )
        )
    (ROOT / "kube-targets.json").write_text(
        json.dumps(dict(workloads=docs, cases=rows))
    )
    print(f"{len(rows)} released Kubernetes administrator target responses")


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
        app.include_router(executors.router)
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
                stored_id = r.json()["id"]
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
                        "id": stored_id,
                        "credential_id": cid,
                        "items": r.json().get("items"),
                        "status": r.status_code,
                    }
                )
            await target_cases(client, results[0]["credential_id"])
            extra = []
            base = results[0]
            route = "/api/runtime-connections/discover-kubernetes-namespaces"
            for label, body, expected in [
                (
                    "draft",
                    {
                        "type": "kubernetes",
                        "credential_id": base["credential_id"],
                        "config": {"context": "b"},
                    },
                    200,
                ),
                ("edit-context", {"id": base["id"], "config": {"context": "b"}}, 200),
                ("wrong-type", {"id": base["id"], "type": "portainer"}, 400),
                ("clear-credential", {"id": base["id"], "credential_id": None}, 400),
                (
                    "missing-credential",
                    {"id": base["id"], "credential_id": 999999},
                    400,
                ),
                ("missing-id", {"id": 999999}, 404),
                (
                    "invalid-policy",
                    {
                        "id": base["id"],
                        "config": {"operation_policy": {"read_retries": 99}},
                    },
                    400,
                ),
                (
                    "ignored-inline",
                    {"id": base["id"], "secrets": {"kubeconfig": "never-use-inline"}},
                    200,
                ),
            ]:
                start = len(calls)
                res = await client.post(route, json=body)
                assert res.status_code == expected, (label, res.status_code)
                extra.append(
                    {
                        "label": label,
                        "body": body,
                        "status": res.status_code,
                        "items": res.json().get("items"),
                        "calls": calls[start:],
                    }
                )
            from unittest.mock import patch

            url = "https://portainer.invalid/prefix"
            r = await client.post(
                "/api/credentials",
                json={
                    "name": "portainer-proof",
                    "type": "portainer_runtime",
                    "secrets": {"api_key": "fixture-portainer"},
                },
            )
            assert r.status_code == 200
            pc = r.json()["id"]
            r = await client.post(
                "/api/runtime-connections",
                json={
                    "name": "portainer",
                    "type": "portainer",
                    "credential_id": pc,
                    "config": {"base_url": url, "endpoint_id": 1},
                },
            )
            assert r.status_code == 200
            pid = r.json()["id"]
            port = []
            requests = []
            original_client = httpx.AsyncClient

            def reply(req):
                assert (
                    str(req.url) == url + "/api/endpoints"
                    and req.headers.get("X-API-Key") == "fixture-portainer"
                )
                requests.append(req.method)
                return httpx.Response(
                    200, json=[{"Id": 5, "Name": "Fixture", "Type": 2, "Status": 1}]
                )

            with patch(
                "httpx.AsyncClient",
                side_effect=lambda **kw: original_client(
                    transport=httpx.MockTransport(reply), **kw
                ),
            ):
                for label, body, expected in [
                    ("saved", {"id": pid}, 200),
                    ("draft", {"config": {"base_url": url}, "credential_id": pc}, 200),
                    (
                        "wrong-type",
                        {"id": pid, "credential_id": base["credential_id"]},
                        400,
                    ),
                    ("incomplete", {"id": pid, "config": {}}, 400),
                    (
                        "invalid-id",
                        {"id": pid, "config": {"base_url": url, "endpoint_id": False}},
                        400,
                    ),
                ]:
                    start = len(requests)
                    res = await client.post(
                        "/api/runtime-connections/discover-portainer-endpoints",
                        json=body,
                    )
                    assert res.status_code == expected
                    port.append(
                        {
                            "label": label,
                            "body": body,
                            "status": res.status_code,
                            "items": res.json().get("items"),
                            "calls": requests[start:],
                        }
                    )
            (ROOT / "portainer-form.json").write_text(json.dumps(port))
        # Disposable material only: the Go listener uses the same synthetic TLS identity at a new loopback port.
        import shutil
        import os

        db = await store._get_connection()
        await db.execute("VACUUM INTO ?", (str(ROOT / "releases.db"),))
        shutil.copyfile(system_secrets_path(), ROOT / "system-secrets.json")
        shutil.copyfile(crt, ROOT / "replay-ca.pem")
        shutil.copyfile(key, ROOT / "replay-key.pem")
        (ROOT / "access").write_text(token.access_token)
        os.chmod(ROOT / "access", 0o600)
        os.chmod(ROOT / "replay-key.pem", 0o600)
        (ROOT / "draft.json").write_text(json.dumps(extra))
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
