"""Record the released admin list/detail response on a disposable instance; no worker."""

import asyncio
import json
from pathlib import Path
import shutil
import subprocess

import httpx
from fastapi import FastAPI
from releasetracker.models import AggregateTracker, TrackerSource, Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import trackers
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
        await store.create_credential(
            Credential(name="fixture-name", type="github", token="fixture-pair-only")
        )
        for name, desc, kind, repo, enabled in [
            ("beta", "Comment Needle", "github", "org/one", True),
            ("Alpha", "first", "container", "nginx", True),
            ("版本跟踪", "例子", "gitea", "CaseOrg/二", False),
            ("a_b", "underscore", "github", "wild/path", True),
        ]:
            sources = [
                TrackerSource(
                    source_key="origin",
                    source_type=kind,
                    source_config={"registry": "registry.invalid", "image": repo}
                    if kind == "container"
                    else {"repo": repo},
                )
            ]
            if name == "Alpha":
                sources.append(
                    TrackerSource(
                        source_key="notes-only",
                        source_type="github",
                        source_rank=2,
                        enabled=False,
                        source_config={"repo": "org/NestedSource"},
                    )
                )
            await store.create_aggregate_tracker(
                AggregateTracker(
                    name=name, enabled=enabled, description=desc, sources=sources
                )
            )
        db = await store._get_connection()
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        app = FastAPI()
        app.include_router(trackers.router)
        app.dependency_overrides[trackers.get_storage] = lambda: store
        app.dependency_overrides[trackers.get_current_admin_user] = lambda: True
        cases = []
        async with httpx.AsyncClient(
            transport=httpx.ASGITransport(app=app), base_url="http://isolated"
        ) as client:
            for skip, limit, search in [
                (0, 20, ""),
                (0, 1, ""),
                (1, 2, ""),
                (90, 2, ""),
                (0, 0, ""),
                (-1, 2, ""),
                (0, -1, ""),
                (0, 20, "  NeEdLe  "),
                (0, 20, "二"),
                (0, 20, "NOTES-ONLY"),
                (0, 20, "NestedSource"),
                (0, 20, "github"),
                (0, 20, "a_b"),
                (0, 20, "%"),
                (0, 20, "missing"),
                (0, 20, "repo"),
            ]:
                response = await client.get(
                    "/api/trackers", params=dict(skip=skip, limit=limit, search=search)
                )
                response.raise_for_status()
                page = response.json()
                assert page["skip"] == skip and page["limit"] == limit
                cases.append(dict(skip=skip, limit=limit, search=search, page=page))
            details = {}
            for item in cases[0]["page"]["items"]:
                url = "/api/trackers/" + item["name"]
                detail = await client.get(url)
                config = await client.get(url + "/config")
                assert (
                    detail.status_code == config.status_code == 200
                    and detail.json() == config.json()
                )
                details[item["name"]] = detail.json()
            missing = await client.get("/api/trackers/missing/config")
            assert missing.status_code == 404
        (root / "admin.json").write_text(
            json.dumps(dict(cases=cases, details=details, missing=missing.json()))
        )
        print(
            f"{len(cases)} released tracker pages and {len(details)} detail/config pairs"
        )
    finally:
        await store.close()


asyncio.run(main())
