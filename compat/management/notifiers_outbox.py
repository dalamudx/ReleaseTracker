"""1.1.19 oracle for notifier CRUD API and all 7 official channel wire payloads."""

import asyncio
import json
from pathlib import Path
import secrets
import shutil
import sqlite3
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import Credential, LoginRequest, User
from releasetracker.notifiers import template_store
from releasetracker.notifiers.factory import build_notifier
from releasetracker.notifiers.templates import builtin, sample_payload
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import notifiers as notifiers_router
from releasetracker.services.auth import AuthService, pwd_context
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
        await store.set_setting("system.timezone", "Asia/Shanghai")
        await store.create_credential(
            Credential(name="pair-proof", type="github", token=secrets.token_urlsafe(24))
        )
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        admin_pw = secrets.token_urlsafe(24)
        await store.update_user_password(admin.id, pwd_context.hash(admin_pw))
        _, admin_pair = await svc.login(LoginRequest(username="admin", password=admin_pw))

        viewer_pw = secrets.token_urlsafe(24)
        await store.create_user(
            User(
                username="viewer",
                email="viewer@example.invalid",
                password_hash=pwd_context.hash(viewer_pw),
            )
        )
        _, viewer_pair = await svc.login(LoginRequest(username="viewer", password=viewer_pw))

        tpl = await template_store.save_template(
            store,
            builtin() | {"name": "Channel Tpl"},
        )

        # Snapshot initial state for Go HTTP replay.
        db = await store._get_connection()
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        app = FastAPI()
        app.include_router(notifiers_router.router)
        app.state.storage = store
        app.state.system_key_manager = keys

        admin_h = {"Authorization": "Bearer " + admin_pair.access_token}
        viewer_h = {"Authorization": "Bearer " + viewer_pair.access_token}
        http_cases = []

        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app, client=("198.51.100.9", 44444)),
            base_url="http://fixture",
        ) as client:

            async def rec(name, method, path, auth="admin", body=None):
                headers = admin_h if auth == "admin" else (viewer_h if auth == "viewer" else {})
                res = await client.request(method, path, headers=headers, json=body)
                try:
                    data = res.json()
                except Exception:
                    data = res.text
                http_cases.append(
                    dict(
                        name=name,
                        method=method,
                        path=path,
                        auth=auth,
                        req=body,
                        code=res.status_code,
                        body=data,
                    )
                )
                return res, data

            await rec("anon-list-401", "GET", "/api/notifiers", auth="none")
            await rec("viewer-list-403", "GET", "/api/notifiers", auth="viewer")
            await rec("list-empty", "GET", "/api/notifiers")
            await rec("create-missing-name-400", "POST", "/api/notifiers", body={"url": "https://example.test/h"})
            await rec("create-missing-url-400", "POST", "/api/notifiers", body={"name": "NoURL"})
            await rec("create-bad-type-400", "POST", "/api/notifiers", body={"name": "BadType", "type": "sms", "url": "https://example.test/h"})
            await rec("create-bad-tpl-400", "POST", "/api/notifiers", body={"name": "BadTpl", "url": "https://example.test/h", "template_id": 9999})

            _, c1 = await rec(
                "create-wecom-201",
                "POST",
                "/api/notifiers",
                body={
                    "name": "Ops WeCom",
                    "type": "wecom",
                    "url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fixture",
                    "events": ["new_release", "executor_run_failed"],
                    "language": "zh",
                    "description": "Ops channel",
                    "template_id": tpl["id"],
                },
            )
            _, c2 = await rec(
                "create-telegram-201",
                "POST",
                "/api/notifiers",
                body={
                    "name": "TG Alerts",
                    "type": "telegram",
                    "url": "https://api.telegram.org/botfixture/sendMessage?chat_id=-100123&message_thread_id=7",
                    "events": ["new_release", "executor_approval_required"],
                    "language": "en",
                },
            )
            await rec(
                "create-dup-400",
                "POST",
                "/api/notifiers",
                body={"name": "Ops WeCom", "url": "https://example.test/dup"},
            )
            await rec("list-paginated", "GET", "/api/notifiers?skip=0&limit=10")
            await rec("list-search", "GET", "/api/notifiers?search=wecom")
            await rec("get-one-200", "GET", f"/api/notifiers/{c1['id']}")
            await rec("get-missing-404", "GET", "/api/notifiers/9999")
            await rec(
                "update-unbind-tpl-200",
                "PUT",
                f"/api/notifiers/{c1['id']}",
                body={"template_id": None, "enabled": False, "language": "en"},
            )
            await rec(
                "update-bad-tpl-400",
                "PUT",
                f"/api/notifiers/{c1['id']}",
                body={"template_id": 9999},
            )
            await rec(
                "update-missing-404",
                "PUT",
                "/api/notifiers/9999",
                body={"enabled": False},
            )
            await rec("delete-ok-200", "DELETE", f"/api/notifiers/{c2['id']}")
            await rec("delete-missing-404", "DELETE", "/api/notifiers/9999")

        # Capture official wire payloads across all 7 channels using 1.1.19 build_notifier.
        wire_cases = []
        scenarios = [
            ("new_release", "zh", "https://console.example/executors"),
            ("executor_run_failed", "en", "https://console.example/executors"),
            ("executor_approval_required", "zh", "https://console.example/executors"),
        ]
        for ch in ("webhook", "wecom", "feishu", "dingtalk", "discord", "slack", "telegram"):
            for event, lang, detail_url in scenarios:
                captured = {}

                async def fake_send(payload, _cap=captured):
                    _cap["wire"] = payload
                    return True

                url = (
                    "https://api.telegram.org/botfixture/sendMessage?chat_id=-100123&message_thread_id=7"
                    if ch == "telegram"
                    else f"https://hooks.example.test/{ch}"
                )
                n = build_notifier(
                    notifier_type=ch,
                    name="OracleChannel",
                    url=url,
                    events=[event],
                    language=lang,
                    template=builtin(),
                    detail_url=detail_url,
                    timezone="Asia/Shanghai",
                )
                n.send_payload = fake_send
                payload = sample_payload(event, "timeout" if event == "executor_run_failed" else "normal")
                ok = await n.notify(event, payload)
                assert ok is True
                wire_cases.append(
                    dict(
                        name=f"wire-{ch}-{event}-{lang}",
                        channel=ch,
                        event=event,
                        language=lang,
                        url=url,
                        detail_url=detail_url,
                        scenario="timeout" if event == "executor_run_failed" else "normal",
                        wire=captured["wire"],
                    )
                )

        (root / "notifiers_meta.json").write_text(
            json.dumps(
                dict(
                    admin_token=admin_pair.access_token,
                    viewer_token=viewer_pair.access_token,
                    http_cases=http_cases,
                    wire_cases=wire_cases,
                ),
                ensure_ascii=False,
            )
        )
    finally:
        await store.close()


asyncio.run(main())
