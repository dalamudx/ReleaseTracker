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
from releasetracker.models import Credential, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import auth, browser_auth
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


asyncio.run(check_rotated() if sys.argv[1:] == ["readback"] else main())
