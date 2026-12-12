"""Replay synthetic GitHub responses through the pinned release without network access."""

import asyncio
import json
from unittest.mock import patch

import httpx
from releasetracker.trackers.github import GitHubTracker

DATE = "2025-01-02T03:04:05Z"
URL = "https://github.com/example/demo/releases/tag/v1.0"
COMMIT = "https://api.github.com/repos/example/demo/commits/abc"
FIELDS = {"name", "tag_name", "version", "app_version", "chart_version", "url", "prerelease", "body", "commit_sha", "published_at", "published_at_source", "source_created_at"}


async def run(mode, scenario):
    calls = []
    fallback = scenario in {"tags", "filtered"}
    token = "fixture" if mode == "graphql_first" or scenario != "release" else None

    def reply(req):
        assert req.url.host == "api.github.com" and req.url.scheme == "https"
        assert req.headers.get("Authorization") == ("Bearer fixture" if token else None)
        path = req.url.path
        status = 200
        payload = json.loads(req.content) if req.content else {}
        if path.endswith("/releases"):
            body = [{"name": "Stable", "tag_name": "v1.0", "html_url": URL, "published_at": DATE, "body": "notes", "prerelease": scenario == "filtered"}]
            if scenario in {"tags", "empty"}:
                body = []
        elif path.endswith("/tags"):
            body = [{"name": "v1.0", "commit": {"sha": "abc", "url": COMMIT}}]
        elif "/commits/" in path:
            status = 404 if scenario == "unknown_sha" else 200
            body = {"sha": "abc", "commit": {"message": "message", "committer": {"date": DATE}}}
        elif "releases(first:" in payload["query"].replace(" ", ""):
            node = {"name": None, "tagName": "v1.0", "url": URL, "publishedAt": DATE, "description": None, "isPrerelease": scenario == "filtered", "tagCommit": {"oid": "abc", "message": "notes"}}
            nodes = [] if scenario in {"tags", "empty"} else [node]
            body = {"data": {"repository": {"releases": {"nodes": nodes}}}}
        else:
            commit = {"__typename": "Commit", "oid": "abc", "message": "message", "committedDate": DATE}
            nodes = [{"name": "v1.0", "target": commit}, {"name": "v2.0", "target": {"__typename": "Tag", "message": "annotation", "target": commit}}]
            body = {"data": {"repository": {"refs": {"nodes": nodes}}}}
        calls.append({"method": req.method, "url": str(req.url), "status": status, "response": body, "variables": payload.get("variables")})
        return httpx.Response(status, json=body)

    client = httpx.AsyncClient(transport=httpx.MockTransport(reply))
    tracker = GitHubTracker("fixture", "example/demo", token=token, fetch_mode=mode)
    with patch("httpx.AsyncClient", return_value=client):
        releases = await tracker.fetch_all(limit=10, fallback_tags=fallback)
    return {"mode": mode, "scenario": scenario, "auth": bool(token), "fallback": fallback, "calls": calls, "rows": [r.model_dump(mode="json", include=FIELDS) for r in releases]}


async def main():
    cases = [await run(mode, scenario) for mode in ("rest_first", "graphql_first") for scenario in ("release", "tags", "empty", "filtered")]
    cases.append(await run("rest_first", "unknown_sha"))
    print(json.dumps(cases, indent=2, sort_keys=True))


asyncio.run(main())
