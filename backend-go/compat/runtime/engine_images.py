"""Read display image references using released adapters and their real SDKs. No network."""
import asyncio
import json
from unittest.mock import patch
from urllib.parse import urlsplit

import docker
import podman
import requests
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.docker import DockerRuntimeAdapter
from releasetracker.executors.podman import PodmanRuntimeAdapter


async def compose_cases(kind, client_type, adapter_type):
    def container(number, image="nginx:1", project="fixture", service="web"):
        return {"Id": str(number) * 64, "Name": f"/replica-{number}", "Names": [f"replica-{number}"], "Image": "sha256:" + "b" * 64,
                "Config": {"Image": image, "Labels": {"com.docker.compose.project": project, "com.docker.compose.service": service}}}

    member = container(1, service="")
    member["Pod"] = "pod-id"
    grouped = container(2)
    grouped["Pod"] = "pod-id"
    grouped["Config"]["Labels"].update({"com.docker.compose.project.working_dir": " /app ", "com.docker.compose.project.config_files": " a.yml,, b.yml "})
    top = container(1)
    top["Labels"] = top["Config"].pop("Labels")
    native = container(1)
    native["Config"]["Labels"]["io.podman.compose.project"] = native["Config"]["Labels"].pop("com.docker.compose.project")
    rows = []
    for name, containers, missing, failed in [
        ("replicas", [container(1), container(2), container(3, project="other")], [], False),
        ("replica-drift", [container(1), container(2, image="nginx:2")], [], True),
        ("empty", [], [], False),
        ("top-labels", [top], [], False),
        ("native-project", [native], [], False),
        ("group-and-pod", [member, grouped, container(3, service="db", image="postgres:1")], [], False),
        ("blank-service", [container(1, service=" ")], [], False),
        ("trim-service", [container(1, service=" web ")], [], False),
        ("name-fallback", [container(1)], ["1" * 64], kind == "docker"),
        ("list-fallback", [container(1)], ["1" * 64, "replica-1"], kind == "docker"),
    ]:
        calls = []

        def send(session, request, **kwargs):
            assert request.method == "GET"
            path = urlsplit(request.url).path
            calls.append(path)
            response = requests.Response()
            response.request, response.url = request, request.url
            response.status_code = 200
            if path.endswith("/containers/json"):
                body = containers
            elif "/containers/" in path and path.endswith("/json"):
                identifier = path.split("/containers/")[1].removesuffix("/json")
                body = next((c for c in containers if identifier in (c["Id"], c["Name"].lstrip("/"))), None)
                if body is None or identifier in missing:
                    response.status_code = 404
                    body = {"message": "private-sentinel"}
            else:
                raise AssertionError(f"unexpected Compose SDK request: {path}")
            response._content = json.dumps(body).encode()
            return response

        with patch.object(requests.Session, "send", send):
            client = client_type(base_url="http://fixture.invalid:2375", version="1.41" if kind == "docker" else "4.0.0")
            config = RuntimeConnectionConfig(name="fixture", type=kind, config={"socket": "tcp://fixture.invalid:2375"})
            adapter = adapter_type(config, client=client)
            ref = {"mode": "docker_compose", "project": "fixture", "services": ["not-a-filter"]}
            images, raised = {}, False
            try:
                images = await adapter.fetch_compose_service_images(ref)
            except Exception:
                if not failed:
                    raise
                raised = True
            try:
                targets = [vars(row) for row in await adapter.discover_targets()]
            except Exception:
                if not (kind == "docker" and missing):
                    raise
                targets = None
            finally:
                await adapter.close()
                client.close()
            assert raised == failed, name
            rows.append(dict(kind=kind, name="compose-" + name, containers=containers, missing=missing, ref=ref, images=images, failed=failed, calls=calls))
            rows[-1]["targets"] = targets
    return rows


async def main():
    rows = []
    for kind, client_type, adapter_type in [
        ("docker", docker.DockerClient, DockerRuntimeAdapter),
        ("podman", podman.PodmanClient, PodmanRuntimeAdapter),
    ]:
        for name, container, image, status in [
            ("configured", {"Config": {"Image": "nginx:1", "Env": ["private-sentinel"]}, "ImageName": "other"}, {}, 200),
            ("inspect-name", {"Config": {"Image": " "}, "ImageName": "nginx:2"}, {}, 200),
            ("first-tag", {}, {"RepoTags": ["", "nginx:3", "nginx:4"]}, 200),
            ("untagged", {}, {"RepoTags": ["<none>:<none>", "nginx:3"]}, 200),
            ("immutable-id", {}, {"RepoTags": []}, 200),
            ("missing", {}, {}, 404),
            ("forbidden", {}, {}, 403),
        ]:
            container = {"Id": "a" * 64, "Image": "sha256:" + "b" * 64, **container}
            image = {"Id": "sha256:" + "b" * 64, **image}
            calls = []

            def send(session, request, **kwargs):
                assert request.method == "GET", request.method
                path = urlsplit(request.url).path
                calls.append(path)
                response = requests.Response()
                response.request = request
                response.url = request.url
                response.status_code = 200
                response.headers["Content-Type"] = "application/json"
                if "/containers/" in path and path.endswith("/json"):
                    body = container if status == 200 else {"message": "private-sentinel"}
                    response.status_code = status
                elif "/images/" in path and path.endswith("/json"):
                    body = image
                else:
                    raise AssertionError(f"unexpected SDK request: {path}")
                response._content = json.dumps(body).encode()
                return response

            with patch.object(requests.Session, "send", send):
                client = client_type(base_url="http://fixture.invalid:2375", version="1.41" if kind == "docker" else "4.0.0")
                config = RuntimeConnectionConfig(name="fixture", type=kind, config={"socket": "tcp://fixture.invalid:2375"})
                adapter = adapter_type(config, client=client)
                ref = {"mode": "container", "container_id": "a" * 64, "container_name": "not-selected"}
                value, failed = "", False
                try:
                    value = await adapter.get_current_image(ref)
                except Exception:
                    if status == 200:
                        raise
                    failed = True
                finally:
                    await adapter.close()
                    client.close()
                assert failed == (status != 200)
                assert calls and all("/containers/" in p or "/images/" in p for p in calls)
                rows.append(dict(kind=kind, name=name, container=container, image=image, status=status, ref=ref, value=value, failed=failed, calls=calls))
        rows.extend(await compose_cases(kind, client_type, adapter_type))
    print(json.dumps(rows))


asyncio.run(main())
