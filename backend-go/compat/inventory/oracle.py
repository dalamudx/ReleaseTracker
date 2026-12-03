"""Inventory the assembled release app without starting lifespan or any worker."""

import ast
import json
from pathlib import Path
import re

from fastapi.routing import APIRoute
from releasetracker.main import app


def milestone(path, method):
    if (
        path
        in (
            "/api/tasks",
            "/api/releases/latest",
            "/api/trackers/{tracker_name}/current",
            "/api/health/ready",
            "/api/health/live",
        )
        and method == "GET"
    ):
        return "M1"
    if path.startswith(
        ("/api/releases", "/api/trackers", "/api/webhooks", "/api/tracker-status")
    ):
        return "M2"
    if path.startswith(
        ("/api/tasks", "/api/executors", "/api/runtime-connections", "/api/ssh-")
    ):
        return "M3"
    return "M4"


def dependencies(dep):
    for child in dep.dependencies:
        yield getattr(child.call, "__name__", type(child.call).__name__)
        yield from dependencies(child)


schema = app.openapi()["paths"]
rows = []
for route in app.routes:
    path = route.path
    for method in sorted((getattr(route, "methods", None) or ["MOUNT"])):
        op = schema.get(path, {}).get(method.lower(), {})
        row = {
            "method": method,
            "path": path,
            "milestone": milestone(path, method),
            "openapi": bool(op),
            "endpoint": route.name,
        }
        if isinstance(route, APIRoute):
            row["endpoint"] = route.endpoint.__module__ + "." + route.endpoint.__name__
            row["dependencies"] = sorted(set(dependencies(route.dependant)))
            row["schema_inputs"] = [
                x["in"] + ":" + x["name"] for x in op.get("parameters", [])
            ]
            if "requestBody" in op:
                row["schema_inputs"] += list(op["requestBody"]["content"])
            row["schema_status"] = sorted(op.get("responses", {}))
        rows.append(row)
assert {r["path"] for r in rows} >= set(schema) | {
    "/assets",
    "/api/health/live",
    "/api/health/ready",
}
rows.append(
    {
        "method": "GET",
        "path": "/{frontend_fallback:path}",
        "openapi": False,
        "endpoint": "static_aware_404_handler",
        "milestone": "M4",
    }
)
base = Path("/app/backend")
cli = ast.parse((base / "src/releasetracker/cli.py").read_text())
commands = sorted(
    n.args[0].value
    for n in ast.walk(cli)
    if isinstance(n, ast.Call)
    and isinstance(n.func, ast.Attribute)
    and n.func.attr == "add_parser"
)
entry = (base / "scripts/docker-entrypoint.sh").read_text()
modes = re.findall(r"^  ([-a-z]+)\)$", entry, re.M)
workers = {
    "scheduler_host": "M2",
    "scheduler": "M2",
    "task_queue": "M2",
    "executor_scheduler": "M3",
    "repository_webhook_scheduler": "M2",
    "readiness": "M3",
    "runtime_health_watch": "M3",
    "notification_outbox": "M4",
    "release_notification_outbox": "M4",
    "admission_notification_outbox": "M4",
}
text = (base / "src/releasetracker/main.py").read_text()
initialized = set(re.findall(r"await (\w+)\.initialize\(", text))
assert initialized <= set(workers) | {
    "storage",
    "system_key_manager",
    "auth_service",
}, initialized - set(workers)
for w in workers:
    assert w in text
print(
    json.dumps(
        {
            "http": sorted(rows, key=lambda r: (r["path"], r["method"])),
            "workers": workers,
            "image_commands": dict.fromkeys(modes, "M4"),
            "cli": dict.fromkeys(commands, "M4"),
        },
        indent=2,
        sort_keys=True,
    )
)
