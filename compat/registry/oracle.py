"""Record real 1.1.19 container discovery using closed, synthetic HTTP exchanges."""

import asyncio
import json
from unittest.mock import patch

import httpx
from releasetracker.trackers.docker import DockerTracker

SHA = "sha256:" + "a" * 64
NEW = "sha256:" + "b" * 64
PUSH = "2024-05-06T07:08:09Z"
MOD = "Mon, 01 Jan 2024 00:00:00 GMT"
CLIENT = httpx.AsyncClient


async def run(provider, scenario):
    host = {"hub": "registry-1.docker.io", "github": "ghcr.io", "quay": "quay.io", "harbor": "registry.example"}[provider]
    image = "fixture/small/app" if provider == "harbor" else "fixture/app"
    calls = []
    tag = "v1.0.0"
    digest = NEW if scenario == "moved" else SHA
    offered = NEW if scenario == "mismatch" else SHA
    token = "fixture:ghp_example" if provider == "github" else "fixture:example"
    tracker = DockerTracker("test", image, registry=host, token=token, credential_name="fixture")

    def reply(req):
        path = req.url.path
        assert req.url.scheme == "https" and "/blobs/" not in path
        auth = req.headers.get("authorization", "")
        auth_class = "none" if not auth else {"Bearer exchanged": "exchanged", "Bearer ghp_example": "github", tracker._get_auth_header(None)["Authorization"]: "configured"}[auth]
        status, headers, body = 200, {}, {}
        if path == "/v2/":
            status = 401
            headers["WWW-Authenticate"] = f'Bearer realm="https://{host}/service/token",service="test"'
        elif path in {"/token", "/service/token"}:
            body = {"access_token": "exchanged"}
        elif path.endswith("/tags/list"):
            if scenario == "denied":
                status = 403
            elif "last" not in req.url.params:
                headers["Link"] = '<?last=empty>; rel="next"'
                body = {"tags": []}
            else:
                body = {"tags": [tag]}
        elif "/manifests/" in path:
            if req.method == "HEAD":
                headers["Last-Modified"] = "Tue, 02 Jan 2024 00:00:00 GMT"
            else:
                headers = {"Docker-Content-Digest": digest, "Last-Modified": MOD}
        elif req.url.host == "hub.docker.com":
            assert not auth
            body = {"name": tag, "digest": offered, "tag_last_pushed": PUSH}
        elif path.startswith("/users/"):
            body = {"login": "fixture", "type": "Organization"}
        elif "/packages/container/" in path:
            body = [{"name": offered, "metadata": {"container": {"tags": [tag]}}, "created_at": PUSH, "updated_at": "2025-01-01T00:00:00Z"}]
        elif path.startswith("/api/v1/"):
            body = {"tags": [{"name": tag, "manifest_digest": offered, "start_ts": 100, "last_modified": PUSH}]}
        elif path.startswith("/api/v2.0/"):
            body = {"digest": offered, "tags": [{"name": tag}], "push_time": PUSH}
        else:
            raise AssertionError(path)
        calls.append({"method": req.method, "url": str(req.url), "auth": auth_class, "status": status, "headers": headers, "body": body})
        return httpx.Response(status, headers=headers, json=body)

    row = error = None
    with patch("httpx.AsyncClient", side_effect=lambda **kwargs: CLIENT(transport=httpx.MockTransport(reply), **kwargs)):
        try:
            releases = await tracker.fetch_all(limit=1)
            assert len(releases) == 1
            row = releases[0].model_dump(mode="json", include={"tag_name", "commit_sha", "registry_created_at", "registry_pushed_at", "registry_modified_at", "published_at"})
        except ValueError as exc:
            if scenario != "denied":
                raise
            error = exc.code
    return {"provider": provider, "host": host, "image": image, "scenario": scenario, "calls": calls, "row": row, "error": error}


async def main():
    rows = [await run(p, s) for p in ["hub", "github", "quay", "harbor"] for s in ["match", "mismatch"]]
    rows.extend([await run("hub", "moved"), await run("harbor", "denied")])
    print(json.dumps(rows, indent=2, sort_keys=True))


asyncio.run(main())
