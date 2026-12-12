"""Released configuration-image projections. Synthetic inputs; no remote writes."""
import asyncio
import json
from unittest.mock import patch

import httpx
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.kubernetes import KubernetesRuntimeAdapter
from releasetracker.executors.portainer import PortainerRuntimeAdapter


async def main():
    rows = []
    for kind in ["Deployment", "StatefulSet", "DaemonSet"]:
        for name, containers, namespace in [
            ("full", [{"name": "web", "image": "nginx:1", "env": [{"name": "PRIVATE", "value": "private-sentinel"}]}, {"name": "sidecar", "image": " nginx:2 "}], "allowed"),
            ("empty", [], "allowed"),
            ("blank", [{"name": "web", "image": "nginx:1"}, {"name": " ", "image": "nginx:2"}, {"name": "sidecar", "image": " "}], "allowed"),
            ("denied", [{"name": "web", "image": "nginx:1"}], "denied"),
        ]:
            adapter = KubernetesRuntimeAdapter(RuntimeConnectionConfig(name="fixture", type="kubernetes", credential_id=1, config={"namespace": "allowed"}))
            ref = {"mode": "kubernetes_workload", "kind": kind, "namespace": namespace, "name": "fixture"}
            images, failed = {}, False
            with patch.object(adapter, "_get_workload", return_value={"containers": containers}) as get:
                try:
                    images = await adapter.fetch_workload_service_images(ref)
                except Exception:
                    if namespace != "denied":
                        raise
                    failed = True
                assert failed == (namespace == "denied")
                rows.append(dict(runtime="kubernetes", name=kind+"-"+name, ref=ref, containers=containers, images=images, failed=failed, calls=get.call_count))
    for name, detail, raw, status in [
        ("normal", {"Type": 2}, "services:\n  web: {image: ' nginx:1 '}\n  build: {build: .}", 200),
        ("variables", {"type": " STANDALONE "}, "services: {web: {image: '${REPO}:${TAG}'}}", 200),
        ("swarm", {"Type": 1}, "services: {}", 200),
        ("git", {"Type": 2, "GitConfig": {"URL": "https://fixture.invalid/repo"}}, "services: {}", 200),
        ("bad-yaml", {"Type": 2}, "services: [", 200),
        ("numeric-service", {"Type": 2}, "services: {123: {image: 'nginx:1'}, web: {image: 'nginx:2'}}", 200),
        ("numeric-image", {"Type": 2}, "services: {web: {image: 123}}", 200),
        ("bool-values", {"Type": 2}, "services: {on: {image: 'nginx:1'}, web: {image: on}}", 200),
        ("duplicate-image", {"Type": 2}, "services: {web: {image: 'nginx:1', image: 'nginx:2'}}", 200),
        ("merge", {"Type": 2}, "x-base: &base {image: 'nginx:1'}\nservices: {web: {<<: *base}}", 200),
        ("normalized-collision", {"Type": 2}, "services: {' web ': {image: 'nginx:1'}, web: {image: 'nginx:2'}}", 200),
        ("empty-file", {"Type": 2}, " ", 200),
        ("missing", {}, "", 404),
        ("forbidden", {}, "", 403),
    ]:
        calls = []
        def respond(req):
            assert req.method == "GET"
            assert req.headers["X-API-Key"] == "fixture-key"
            assert req.url.params["endpointId"] == "1"
            calls.append(req.url.path)
            assert req.url.path in ("/api/stacks/2", "/api/stacks/2/file")
            return httpx.Response(status, json={"StackFileContent": raw} if req.url.path.endswith("/file") else detail)
        config = RuntimeConnectionConfig(name="fixture", type="portainer", credential_id=2, config={"base_url": "https://fixture.invalid", "endpoint_id": 1}, secrets={"api_key": "fixture-key"})
        adapter = PortainerRuntimeAdapter(config)
        make_client = httpx.AsyncClient
        images, failed = {}, False
        ref = {"mode": "portainer_stack", "endpoint_id": 1, "stack_id": 2, "stack_name": "fixture", "stack_type": "standalone"}
        with patch("httpx.AsyncClient", side_effect=lambda **kw: make_client(transport=httpx.MockTransport(respond), **kw)):
            try:
                images = await adapter.fetch_stack_service_images(ref)
            except Exception:
                if name not in {"swarm", "git", "empty-file", "missing", "forbidden"}:
                    raise
                failed = True
            finally:
                await adapter.close()
        assert failed == (name in {"swarm", "git", "empty-file", "missing", "forbidden"})
        rows.append(dict(runtime="portainer", name=name, detail=detail, raw=raw, status=status, ref=ref, images=images, failed=failed, calls=len(calls)))
    print(json.dumps(rows))


asyncio.run(main())
