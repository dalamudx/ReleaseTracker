"""1.1.19 oracle for global settings validation, reserved keys, CORS, trusted proxy, security headers, and login rate limiting."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import auth, browser_auth, settings as settings_router
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.http_security import configure_http_security
from releasetracker.services.inbound_policy import load_policy
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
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
        await store.create_credential(
            Credential(
                name="pair-proof", type="github", token=secrets.token_urlsafe(24)
            )
        )
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        pw = secrets.token_urlsafe(24)
        await store.update_user_password(user.id, pwd_context.hash(pw))
        _, pair = await svc.login(LoginRequest(username="admin", password=pw))

        db = await store._get_connection()
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        app = FastAPI()
        configure_http_security(app)
        app.include_router(settings_router.router)
        app.include_router(auth.router)
        app.include_router(browser_auth.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        app.state.inbound_policy = await load_policy(store)
        auth_h = {"Authorization": "Bearer " + pair.access_token}

        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, client=("198.51.100.9", 44444)),
            base_url="http://fixture",
        ) as client:

            async def rec(name, method, path, headers=None, body=None):
                res = await client.request(
                    method, path, headers=headers or {}, json=body
                )
                try:
                    data = res.json()
                except Exception:
                    data = res.text
                if name == "list-defaults":
                    data = {item["key"]: item["value"] for item in data}
                elif (
                    method == "POST"
                    and path == "/api/settings"
                    and res.status_code == 200
                ):
                    data = {"key": data["key"], "value": data["value"]}
                cases.append(
                    dict(
                        name=name,
                        method=method,
                        path=path,
                        code=res.status_code,
                        body=data,
                        acao=res.headers.get("access-control-allow-origin", ""),
                        nosniff=res.headers.get("x-content-type-options", ""),
                        xfo=res.headers.get("x-frame-options", ""),
                    )
                )

            await rec("list-defaults", "GET", "/api/settings", auth_h)
            await rec(
                "reserved-post-403",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.admin_user_id", "value": "99"},
            )
            await rec(
                "reserved-del-403",
                "DELETE",
                "/api/settings/system.metrics_token_digest",
                auth_h,
            )
            await rec(
                "removed-backup-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.backup_daily_retention", "value": "7"},
            )
            await rec(
                "cors-wildcard-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.cors_origins", "value": "https://*.example"},
            )
            await rec(
                "proxy-mixed-star-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.forwarded_allow_ips", "value": "*\n127.0.0.1"},
            )
            await rec(
                "fake-ip-loopback-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.webhook_fake_ip_cidrs", "value": "127.0.0.0/8"},
            )
            await rec(
                "fake-ip-meta-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.webhook_fake_ip_cidrs", "value": "100.100.100.200/32"},
            )
            await rec(
                "fake-ip-non-cidr-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.webhook_fake_ip_cidrs", "value": "198.18.0.1"},
            )
            await rec(
                "fake-ip-ok",
                "POST",
                "/api/settings",
                auth_h,
                {
                    "key": "system.webhook_fake_ip_cidrs",
                    "value": "198.18.0.0/15\n198.18.0.0/15",
                },
            )
            await rec(
                "health-interval-299-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.runtime_health_interval_seconds", "value": "299"},
            )
            await rec(
                "health-interval-300-ok",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.runtime_health_interval_seconds", "value": "300"},
            )
            await rec(
                "timezone-bad-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.timezone", "value": "Mars/Olympus"},
            )
            await rec(
                "timezone-ok",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.timezone", "value": "Asia/Shanghai"},
            )
            await rec(
                "loglevel-ok",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.log_level", "value": "debug"},
            )
            await rec(
                "base-url-http-400",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.base_url", "value": "http://console.example"},
            )
            await rec(
                "base-url-ok",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.base_url", "value": "https://Console.Example:443/"},
            )
            await rec(
                "cors-save-ok",
                "POST",
                "/api/settings",
                auth_h,
                {"key": "system.cors_origins", "value": "https://ui.example/"},
            )
            await rec(
                "cors-preflight-allowed",
                "OPTIONS",
                "/api/settings",
                {
                    "Origin": "https://ui.example",
                    "Access-Control-Request-Method": "GET",
                },
            )
            await rec(
                "cors-preflight-denied",
                "OPTIONS",
                "/api/settings",
                {
                    "Origin": "https://evil.example",
                    "Access-Control-Request-Method": "GET",
                },
            )
            await rec(
                "del-fake-ip",
                "DELETE",
                "/api/settings/system.webhook_fake_ip_cidrs",
                auth_h,
            )

        (root / "settings_meta.json").write_text(
            json.dumps(dict(admin_token=pair.access_token, admin_pw=pw, cases=cases))
        )
    finally:
        await store.close()


asyncio.run(main())
