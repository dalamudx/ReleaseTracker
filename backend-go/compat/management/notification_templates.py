"""1.1.19 oracle for notification templates CRUD, translations, preview, budgets, and safety rejections."""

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
from releasetracker.notifiers.templates import EVENTS, builtin
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import notification_templates as tpl_router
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

        # Create a non-admin viewer to verify 403 enforcement.
        viewer_pw = secrets.token_urlsafe(24)
        await store.create_user(User(username="viewer", email="viewer@example.invalid", password_hash=pwd_context.hash(viewer_pw)))
        _, viewer_pair = await svc.login(LoginRequest(username="viewer", password=viewer_pw))

        # Pre-seed a template written by 1.1.19 and referenced by a notifier.
        prebound = await template_store.save_template(
            store,
            builtin()
            | {
                "name": "Prebound Legacy",
                "body": "{% macro row(s) %}{{ s.name }}={{ s.check_label }}{% endmacro %}{% for s in services %}{{ row(s) }} {% endfor %}{{ labels.custom }}",
                "translations": {
                    "zh": {"custom": "遗留自定义 & <ok>"},
                    "en": {"custom": "Legacy Custom & <ok>"},
                },
            },
        )
        await store.create_notifier(
            {
                "name": "Bound Hook",
                "type": "webhook",
                "url": "https://example.test/hook",
                "template_id": prebound["id"],
            }
        )

        # Snapshot initial state before replaying HTTP requests.
        db = await store._get_connection()
        with sqlite3.connect(root / "releases.db") as target:
            await db.backup(target)
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

        app = FastAPI()
        app.include_router(tpl_router.router)
        app.state.storage = store
        app.state.system_key_manager = keys

        admin_h = {"Authorization": "Bearer " + admin_pair.access_token}
        viewer_h = {"Authorization": "Bearer " + viewer_pair.access_token}
        cases = []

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
                cases.append(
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

            # 1. Auth boundaries
            await rec("anon-list-401", "GET", "/api/notification-templates", auth="none")
            await rec("viewer-list-403", "GET", "/api/notification-templates", auth="viewer")
            await rec("viewer-preview-403", "POST", "/api/notification-templates/preview", auth="viewer", body=builtin())

            # 2. Catalog list (reads 1.1.19 prebound template + references_count)
            await rec("list-initial", "GET", "/api/notification-templates")

            # 3. Preview all 10 events x 2 languages with Asia/Shanghai timezone
            for lang in ("zh", "en"):
                for ev in EVENTS:
                    await rec(
                        f"preview-{lang}-{ev}",
                        "POST",
                        "/api/notification-templates/preview",
                        body=builtin() | {"event": ev, "language": lang, "channel": "wecom", "scenario": "normal"},
                    )

            # 4. Preview all scenarios & channels
            for scenario in ("timeout", "no_healthcheck", "unchecked", "many"):
                await rec(
                    f"preview-scenario-{scenario}",
                    "POST",
                    "/api/notification-templates/preview",
                    body=builtin()
                    | {
                        "event": "executor_health_check_result",
                        "language": "zh",
                        "channel": "wecom",
                        "scenario": scenario,
                    },
                )
            await rec(
                "preview-scenario-container",
                "POST",
                "/api/notification-templates/preview",
                body=builtin()
                | {"event": "new_release", "language": "zh", "channel": "webhook", "scenario": "container"},
            )

            # 5. Custom translations, macro, and WeCom 4096-byte UTF-8 budget truncation
            custom_tpl = builtin() | {
                "name": "Custom Preview",
                "body": "{% macro item(s) %}[{{ s.name }}]{% endmacro %}{% for s in services %}{{ item(s) }}{% endfor %} :: {{ labels.greeting }}",
                "translations": {"zh": {"greeting": "你好模板"}, "en": {"greeting": "Hello Template"}},
            }
            for lang in ("zh", "en"):
                await rec(
                    f"preview-custom-{lang}",
                    "POST",
                    "/api/notification-templates/preview",
                    body=custom_tpl | {"event": "executor_run_success", "language": lang, "channel": "webhook", "scenario": "normal"},
                )
            await rec(
                "preview-wecom-budget-truncation",
                "POST",
                "/api/notification-templates/preview",
                body=builtin()
                | {
                    "body": "好" * 4000,
                    "event": "executor_run_failed",
                    "language": "zh",
                    "channel": "wecom",
                    "scenario": "timeout",
                },
            )

            # 6. Validation & security rejections (422)
            reject_cases = [
                ("reject-bad-event", builtin() | {"event": "unknown_event"}),
                ("reject-bad-lang", builtin() | {"language": "fr"}),
                ("reject-bad-channel", builtin() | {"channel": "sms"}),
                ("reject-bad-scenario", builtin() | {"scenario": "bogus"}),
                ("reject-null-trans", builtin() | {"translations": {"zh": None}}),
                ("reject-multiply", builtin() | {"body": "a\nb\n{{ 'x' * 10 }}"}),
                ("reject-include", builtin() | {"body": "{% include '/etc/passwd' %}"}),
                ("reject-dunder", builtin() | {"body": "{{ subject.__class__ }}"}),
                ("reject-undefined", builtin() | {"body": "{{ missing.field }}"}),
                ("reject-unknown-filter", builtin() | {"body": "{{ subject.name | no_such_filter }}"}),
                ("reject-empty-title", builtin() | {"title": "   "}),
                ("reject-title-over-512", builtin() | {"title": "t" * 513}),
            ]
            for cname, payload in reject_cases:
                await rec(cname, "POST", "/api/notification-templates/preview", body=payload)

            # 7. CRUD lifecycle: create, duplicate 409, invalid create 422, update, stale revision 409, delete in-use 409, delete ok, delete missing 409
            _, created = await rec(
                "crud-create",
                "POST",
                "/api/notification-templates",
                body=builtin()
                | {
                    "name": "Ops Custom",
                    "body": "{{ labels.custom }} {{ subject.name }}",
                    "translations": {"zh": {"custom": "运维"}, "en": {"custom": "Ops"}},
                },
            )
            created_id = created["id"]
            await rec(
                "crud-create-dup-409",
                "POST",
                "/api/notification-templates",
                body=builtin() | {"name": "Ops Custom"},
            )
            await rec(
                "crud-create-invalid-422",
                "POST",
                "/api/notification-templates",
                body=builtin() | {"name": "Broken", "body": "{{ missing.field }}"},
            )
            await rec(
                "crud-update-ok",
                "PUT",
                f"/api/notification-templates/{created_id}",
                body=created | {"body": "{{ subject.name }} updated"},
            )
            await rec(
                "crud-update-stale-409",
                "PUT",
                f"/api/notification-templates/{created_id}",
                body=created | {"body": "{{ subject.name }} stale"},
            )
            await rec(
                "crud-delete-in-use-409",
                "DELETE",
                f"/api/notification-templates/{prebound['id']}",
            )
            await rec(
                "crud-delete-ok",
                "DELETE",
                f"/api/notification-templates/{created_id}",
            )
            await rec(
                "crud-delete-missing-409",
                "DELETE",
                "/api/notification-templates/99999",
            )

        (root / "templates_meta.json").write_text(
            json.dumps(
                dict(
                    admin_token=admin_pair.access_token,
                    viewer_token=viewer_pair.access_token,
                    prebound_id=prebound["id"],
                    cases=cases,
                ),
                ensure_ascii=False,
            )
        )
    finally:
        await store.close()


asyncio.run(main())
