"""Read-only provider conversations using the real 1.1.19 tracker and synthetic servers."""

import asyncio
import json
import logging
from unittest.mock import patch

import httpx
from releasetracker.trackers import GiteaTracker, GitLabTracker, HelmTracker

CLIENT = httpx.AsyncClient
DATE = "2024-01-02T03:04:05Z"
FIELDS = {"name", "tag_name", "version", "app_version", "chart_version", "url", "prerelease", "body", "commit_sha", "published_at", "published_at_source", "source_created_at"}


async def run(kind, scenario):
    site = "https://source.example/sub"
    auth = scenario != "empty"
    args = {"name": "fixture", "token": "fixture" if auth else None}
    if kind == "helm":
        tracker = HelmTracker(repo=site, chart="demo", **args)
    elif kind == "gitlab":
        tracker = GitLabTracker(project="group/sub/demo", instance=site, **args)
    else:
        tracker = GiteaTracker(repo="team/demo", instance=site, **args)
    calls = []

    def reply(req):
        assert req.url.host == "source.example" and req.url.scheme == "https"
        if kind == "gitlab":
            assert req.headers.get("PRIVATE-TOKEN") == ("fixture" if auth else None)
        else:
            value = "token fixture" if kind == "gitea" else "Bearer fixture"
            assert req.headers.get("Authorization") == (value if auth else None)
        path = req.url.path
        status, response = 200, None
        if kind == "helm":
            quote = "" if scenario == "unquoted" else '"'
            response = f'entries:\n  demo:\n    - version: "1.2.3"\n      appVersion: "9.0"\n    - version: "2.0.0"\n      appVersion: "1.0"\n      digest: abc\n      created: {quote}{DATE}{quote}\n'
            if scenario == "empty":
                response = "entries: {}"
            elif scenario == "denied":
                status = 403
        elif path.endswith("/releases"):
            data = [{"tag_name": "v2.0", "released_at": DATE, "published_at": DATE, "target_commitish": "abc", "commit": {"id": "abc"}}]
            if scenario in {"empty", "tags", "failed_tags"}:
                data = []
            elif scenario in {"enrich", "missing_commit"}:
                del data[0]["commit"]
            elif scenario in {"denied", "denied_fallback"}:
                status, data = 403, {}
            response = json.dumps(data)
        elif path.endswith("/tags"):
            status = 503 if scenario == "failed_tags" else 200
            response = json.dumps([{"name": "v1.0", "tag_name": "v1.0", "message": "annotated", "commit": {"sha": "abc", "id": "abc", "created": DATE, "authored_date": DATE}}])
        elif path.endswith("/tags/v2.0"):
            status = 404 if scenario == "missing_commit" else 200
            response = json.dumps({"commit": {"id": "recovered"}} if status == 200 else {})
        else:
            raise AssertionError(path)
        calls.append({"method": req.method, "url": str(req.url), "status": status, "body": response})
        return httpx.Response(status, text=response)

    fallback = scenario in {"tags", "failed_tags", "denied_fallback"}
    rows, error = None, None
    with patch("httpx.AsyncClient", side_effect=lambda **kwargs: CLIENT(transport=httpx.MockTransport(reply), **kwargs)):
        try:
            releases = await tracker.fetch_all(limit=1, fallback_tags=fallback)
            rows = [r.model_dump(mode="json", include=FIELDS) for r in releases]
        except (httpx.HTTPError, ValueError, TypeError) as exc:
            error = type(exc).__name__
    return {"kind": kind, "scenario": scenario, "auth": auth, "fallback": fallback, "calls": calls, "rows": rows, "error": error}


async def main():
    logging.disable(logging.WARNING)
    cases = []
    for kind in ["gitea", "gitlab", "helm"]:
        scenarios = ["release", "empty", "denied"]
        scenarios += ["unquoted"] if kind == "helm" else ["tags", "failed_tags", "denied_fallback"]
        if kind == "gitlab":
            scenarios.extend(["enrich", "missing_commit"])
        for scenario in scenarios:
            cases.append(await run(kind, scenario))
    print(json.dumps(cases, sort_keys=True, indent=2))


asyncio.run(main())
