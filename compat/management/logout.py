"""Replay released logout against a private pair of sessions; never start workers."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import sys
import sqlite3
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest, User
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import (
    auth,
    browser_auth,
    oidc as oidc_router,
    oidc_admin as oidc_admin_router,
)
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.browser_sessions import _csrf
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


async def check_rotated():
    root = Path("/replay")
    pair = json.loads((root / "rotated.json").read_text())
    old = json.loads((root / "issued.json").read_text())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        svc = AuthService(store, keys)
        assert pair["token_type"] == "Bearer" and pair["expires_in"] == 1800
        assert (await svc.get_current_user(pair["access_token"])).username == "admin"
        for check, token in [
            (svc.get_current_user, old["access_token"]),
            (svc.refresh_token, old["refresh_token"]),
        ]:
            try:
                await check(token)
            except ValueError:
                pass
            else:
                raise AssertionError("rotated session still accepted")
        fresh = await svc.refresh_token(pair["refresh_token"])
        assert (await svc.get_current_user(fresh.access_token)).username == "admin"
    finally:
        await store.close()


async def browser_cases(app, token, root):
    from http.cookies import SimpleCookie

    cases = []
    current = previous = {}
    for action, origin, mode in [
        ("migrate", "", "no-header"),
        ("migrate", "https://foreign.invalid", ""),
        ("migrate", "https://fixture", ""),
        ("refresh", "", "no-csrf"),
        ("refresh", "", ""),
        ("refresh", "", "stale"),
        ("logout", "https://foreign.invalid", ""),
        ("logout", "", ""),
        ("refresh", "", "stale"),
    ]:
        jar = previous if mode == "stale" else current
        headers = {} if mode == "no-header" else {"X-ReleaseTracker-Browser": "1"}
        if origin:
            headers["Origin"] = origin
        if jar:
            headers["Cookie"] = "; ".join(f"{k}={v}" for k, v in jar.items())
            if mode != "no-csrf":
                headers["X-CSRF-Token"] = jar["__Host-releasetracker-csrf"]
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="https://fixture"
        ) as client:
            res = await client.post(
                "/api/auth/browser/" + action,
                headers=headers,
                json={"refresh_token": token} if action == "migrate" else None,
            )
        cookies, fresh = [], {}
        for line in res.headers.get_list("set-cookie"):
            parsed = SimpleCookie()
            parsed.load(line)
            for k, m in parsed.items():
                age = int(m["max-age"])
                cookies.append(
                    [
                        k,
                        age,
                        bool(m["secure"]),
                        bool(m["httponly"]),
                        m["samesite"].lower(),
                        m["path"],
                        m["domain"],
                    ]
                )
                if age > 0:
                    fresh[k] = m.value
        if res.status_code == 200:
            previous, current = current, fresh
        cases.append(
            dict(
                action=action,
                origin=origin,
                mode=mode,
                code=res.status_code,
                body=res.json(),
                cache=res.headers.get("cache-control", ""),
                cookies=cookies,
            )
        )
    (root / "browser.json").write_text(json.dumps(cases))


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
                name="fixture-proof", type="github", token=secrets.token_urlsafe(32)
            )
        )
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        secret = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(secret))
        login = LoginRequest(username="admin", password=secret)
        _, a = await svc.login(login)
        _, b = await svc.login(login)
        assert a.access_token != b.access_token
        app = FastAPI()
        app.include_router(auth.router)
        app.state.storage, app.state.system_key_manager = store, keys
        db = await store._get_connection()
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        (root / "issued.json").write_text(a.model_dump_json())
        if sys.argv[1:] == ["oidc"]:
            app.include_router(oidc_router.router)
            app.include_router(oidc_admin_router.router)
            await oidc_cases(app, store, a.access_token, secret, root)
            return
        if sys.argv[1:] == ["local-auth"]:
            app.include_router(browser_auth.router)
            await local_auth_cases(app, store, user, secret, root)
            return
        if sys.argv[1:] == ["browser-session"]:
            app.include_router(browser_auth.router)
            await browser_cases(app, a.refresh_token, root)
            return
        csrf = _csrf(b.refresh_token, "fixture")
        cookie = f"releasetracker-access={b.access_token}; releasetracker-refresh={b.refresh_token}; releasetracker-csrf={csrf}"
        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://fixture"
        ) as client:
            for headers in [
                {},
                {"Cookie": cookie},
                {"Cookie": cookie, "Authorization": "Bearer unknown"},
                {"Cookie": cookie, "Authorization": "Bearer " + a.access_token},
                {"Authorization": "Bearer " + a.access_token},
                {"Cookie": cookie, "X-CSRF-Token": csrf},
            ]:
                res = await client.post("/api/auth/logout", headers=headers)
                rows = await db.execute_fetchall(
                    "SELECT token_hash,refresh_token_hash FROM sessions ORDER BY token_hash"
                )
                cases.append(
                    dict(
                        headers=headers,
                        code=res.status_code,
                        body=res.json(),
                        pairs=[list(row) for row in rows],
                    )
                )
        (root / "logout.json").write_text(json.dumps(cases))
    finally:
        await store.close()


async def local_auth_cases(app, store, admin, secret, root):
    from http.cookies import SimpleCookie

    paused_secret = secrets.token_urlsafe(24)
    viewer_secret = secrets.token_urlsafe(24)
    new_secret = secrets.token_urlsafe(24)
    await store.create_user(
        User(
            username="paused",
            email="paused@example.test",
            password_hash=pwd_context.hash(paused_secret),
            status="inactive",
        )
    )
    await store.create_user(
        User(
            username="viewer",
            email="viewer@example.test",
            password_hash=pwd_context.hash(viewer_secret),
            status="active",
        )
    )
    db = await store._get_connection()
    with sqlite3.connect(root / "releases.db") as target:
        await db.backup(target)
    (root / "local_creds.json").write_text(
        json.dumps(
            dict(
                admin_secret=secret,
                paused_secret=paused_secret,
                viewer_secret=viewer_secret,
                new_secret=new_secret,
            )
        )
    )

    cases = []
    admin_access = viewer_access = ""
    jar = {}
    steps = [
        ("login", "wrong", dict(username="admin", password="wrong")),
        ("login", "missing", dict(username="ghost", password=secret)),
        ("login", "inactive", dict(username="paused", password=paused_secret)),
        ("login", "viewer", dict(username="viewer", password=viewer_secret)),
        ("login", "admin", dict(username="admin", password=secret)),
        ("token", "wrong", dict(username="admin", password="wrong")),
        ("token", "admin", dict(username="admin", password=secret)),
        ("browser-login", "no-header", dict(username="admin", password=secret)),
        ("browser-login", "bad-origin", dict(username="admin", password=secret)),
        ("browser-login", "ok", dict(username="admin", password=secret)),
        ("register", "anon", dict(username="u", email="u@example.test", password="p")),
        (
            "register",
            "viewer",
            dict(username="u", email="u@example.test", password="p"),
        ),
        ("register", "admin", dict(username="u", email="u@example.test", password="p")),
        ("change-password", "anon", dict(old_password=secret, new_password=new_secret)),
        (
            "change-password",
            "no-csrf",
            dict(old_password=secret, new_password=new_secret),
        ),
        (
            "change-password",
            "bad-bearer",
            dict(old_password=secret, new_password=new_secret),
        ),
        (
            "change-password",
            "bad-old",
            dict(old_password="wrong", new_password=new_secret),
        ),
        ("change-password", "ok", dict(old_password=secret, new_password=new_secret)),
        ("login", "old-after-change", dict(username="admin", password=secret)),
        ("login", "new-after-change", dict(username="admin", password=new_secret)),
    ]
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="https://fixture"
    ) as client:
        for action, mode, payload in steps:
            client.cookies.clear()
            headers = {}
            path = "/api/auth/" + (
                "browser/login" if action == "browser-login" else action
            )
            if action == "browser-login":
                if mode != "no-header":
                    headers["X-ReleaseTracker-Browser"] = "1"
                if mode == "bad-origin":
                    headers["Origin"] = "https://foreign.invalid"
                elif mode == "ok":
                    headers["Origin"] = "https://fixture"
            elif action == "register":
                if mode == "viewer":
                    headers["Authorization"] = "Bearer " + viewer_access
                elif mode == "admin":
                    headers["Authorization"] = "Bearer " + admin_access
            elif action == "change-password":
                if mode == "no-csrf":
                    headers["Cookie"] = "; ".join(f"{k}={v}" for k, v in jar.items())
                elif mode == "bad-bearer":
                    headers["Authorization"] = "Bearer unknown"
                elif mode in ("bad-old", "ok"):
                    headers["Cookie"] = "; ".join(f"{k}={v}" for k, v in jar.items())
                    headers["X-CSRF-Token"] = jar["__Host-releasetracker-csrf"]
            if action == "token":
                res = await client.post(path, headers=headers, data=payload)
            else:
                res = await client.post(path, headers=headers, json=payload)
            raw_body = res.json()
            norm = raw_body
            if res.status_code == 200 and action == "login":
                if mode == "admin":
                    admin_access = raw_body["token"]["access_token"]
                elif mode == "viewer":
                    viewer_access = raw_body["token"]["access_token"]
                norm = dict(
                    user=raw_body["user"],
                    token_type=raw_body["token"]["token_type"],
                    expires_in=raw_body["token"]["expires_in"],
                )
            elif res.status_code == 200 and action == "token":
                norm = dict(
                    token_type=raw_body["token_type"],
                    expires_in=raw_body["expires_in"],
                )
            cookies, fresh = [], {}
            for line in res.headers.get_list("set-cookie"):
                parsed = SimpleCookie()
                parsed.load(line)
                for k, m in parsed.items():
                    age = int(m["max-age"])
                    cookies.append(
                        [
                            k,
                            age,
                            bool(m["secure"]),
                            bool(m["httponly"]),
                            m["samesite"].lower(),
                            m["path"],
                            m["domain"],
                        ]
                    )
                    if age > 0:
                        fresh[k] = m.value
            if action == "browser-login" and res.status_code == 200:
                jar = fresh
            cases.append(
                dict(
                    action=action,
                    mode=mode,
                    code=res.status_code,
                    body=norm,
                    www_auth=res.headers.get("www-authenticate", ""),
                    cache=res.headers.get("cache-control", ""),
                    cookies=cookies,
                )
            )
    (root / "local_auth.json").write_text(json.dumps(cases))


async def check_local_auth_readback():
    root = Path("/replay")
    creds = json.loads((root / "local_creds.json").read_text())
    out = json.loads((root / "local_out.json").read_text())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        svc = AuthService(store, keys)
        assert (await svc.get_current_user(out["access_token"])).username == "admin"
        rotated = await svc.refresh_token(out["refresh_token"])
        assert (await svc.get_current_user(rotated.access_token)).username == "admin"
        try:
            await svc.login(
                LoginRequest(username="admin", password=creds["admin_secret"])
            )
        except ValueError as exc:
            assert str(exc) == "Invalid credentials"
        else:
            raise AssertionError("old password still accepted after Go change-password")
        user, pair = await svc.login(
            LoginRequest(username="admin", password=creds["new_secret"])
        )
        assert user.username == "admin"
        assert (await svc.get_current_user(pair.access_token)).username == "admin"
    finally:
        await store.close()


async def oidc_cases(app, store, admin_token, secret, root):
    await store.set_setting("system.base_url", "https://console.example:443/")
    db = await store._get_connection()
    with sqlite3.connect(root / "releases.db") as target:
        await db.backup(target)
    client_secret = "oidc-secret-" + secrets.token_urlsafe(12)
    (root / "oidc_creds.json").write_text(
        json.dumps(
            dict(
                admin_token=admin_token,
                admin_secret=secret,
                client_secret=client_secret,
            )
        )
    )
    auth_h = {"Authorization": "Bearer " + admin_token}
    provider_payload = dict(
        name="Corp SSO",
        slug="corp-sso",
        issuer_url="https://idp.example.test/realms/main",
        discovery_enabled=False,
        client_id="rt-client",
        client_secret=client_secret,
        authorization_url="https://idp.example.test/auth",
        token_url="https://idp.example.test/token",
        jwks_uri="https://idp.example.test/jwks",
        scopes="openid email profile",
        enabled=True,
        description="Primary IdP",
    )
    cases = []
    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="https://console.example"
    ) as client:

        async def record(name, method, path, headers=None, body=None):
            client.cookies.clear()
            res = await client.request(method, path, headers=headers or {}, json=body)
            data = res.json()
            if name in ("list-admin", "get-admin"):
                items = data if isinstance(data, list) else [data]
                for item in items:
                    assert "client_secret" not in item
                    item.pop("created_at", None)
                    item.pop("updated_at", None)
            cases.append(
                dict(
                    name=name, method=method, path=path, code=res.status_code, body=data
                )
            )
            return res, data

        await record("list-unauth", "GET", "/api/oidc-providers")
        await record(
            "create-http-rejected",
            "POST",
            "/api/oidc-providers",
            auth_h,
            {**provider_payload, "issuer_url": "http://idp.example.test"},
        )
        _, created = await record(
            "create-ok", "POST", "/api/oidc-providers", auth_h, provider_payload
        )
        pid = created["id"]
        await record(
            "create-second-409",
            "POST",
            "/api/oidc-providers",
            auth_h,
            {**provider_payload, "slug": "second"},
        )
        await record("list-admin", "GET", "/api/oidc-providers", auth_h)
        await record("get-admin", "GET", f"/api/oidc-providers/{pid}", auth_h)
        await record("public-unbound", "GET", "/api/auth/oidc/providers")
        await record("authorize-unbound", "GET", "/api/auth/oidc/corp-sso/authorize")
        await record(
            "binding-status-unbound", "GET", "/api/oidc-providers/admin-binding", auth_h
        )
        await record(
            "update-unbound-keep-secret",
            "PUT",
            f"/api/oidc-providers/{pid}",
            auth_h,
            dict(name="Corp SSO v2"),
        )
        # Verify secret preserved after update without client_secret
        stored = await store.get_oauth_provider("corp-sso")
        assert stored is not None and stored.client_secret == client_secret
        await store.bind_admin_oidc_identity(
            "https://idp.example.test/realms/main", "admin-sub-1"
        )
        await record(
            "binding-status-bound", "GET", "/api/oidc-providers/admin-binding", auth_h
        )
        await record("public-bound", "GET", "/api/auth/oidc/providers")
        await record(
            "update-bound-409",
            "PUT",
            f"/api/oidc-providers/{pid}",
            auth_h,
            dict(name="Blocked"),
        )
        await record("delete-bound-409", "DELETE", f"/api/oidc-providers/{pid}", auth_h)
        await record(
            "unbind-wrong-pw",
            "POST",
            "/api/oidc-providers/admin-binding/unbind",
            auth_h,
            dict(current_password="wrong"),
        )
        await record(
            "unbind-ok",
            "POST",
            "/api/oidc-providers/admin-binding/unbind",
            auth_h,
            dict(current_password=secret),
        )
        await record("delete-ok", "DELETE", f"/api/oidc-providers/{pid}", auth_h)
        await record("get-deleted-404", "GET", f"/api/oidc-providers/{pid}", auth_h)
    (root / "oidc_cases.json").write_text(json.dumps(cases))


async def check_oidc_readback():
    root = Path("/replay")
    out = json.loads((root / "oidc_out.json").read_text())
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        p = await store.get_oauth_provider(out["slug"])
        assert p is not None and p.client_secret == out["client_secret"]
        binding = await store.get_admin_oidc_binding()
        assert binding == (out["issuer"], out["subject"])
        svc = AuthService(store, keys)
        assert (await svc.get_current_user(out["access_token"])).username == "admin"
    finally:
        await store.close()


if sys.argv[1:] == ["readback"]:
    asyncio.run(check_rotated())
elif sys.argv[1:] == ["local-auth-readback"]:
    asyncio.run(check_local_auth_readback())
elif sys.argv[1:] == ["oidc-readback"]:
    asyncio.run(check_oidc_readback())
else:
    asyncio.run(main())
