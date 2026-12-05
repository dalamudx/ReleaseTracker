"""Read the released Docker/Podman compatibility identity with synthetic, read-only responses."""

import asyncio
import json
from types import SimpleNamespace
from releasetracker.executors import portainer_identity


async def main():
    out = []
    for label in (
        "docker",
        "podman",
        "random-id",
        "rootless-changed",
        "other-endpoint",
        "no-component",
        "missing-tls",
        "invalid-root",
        "missing-host",
        "reserved-docker-id",
        "denied",
    ):
        info = {"ID": "native-docker"}
        route = {
            "Id": 4,
            "Type": 1,
            "URL": "unix:///run/podman/podman.sock",
            "TLSConfig": {"TLS": False, "TLSSkipVerify": False},
        }
        version = {"Components": [{"Name": "Podman Engine"}]}
        if label not in ("docker", "reserved-docker-id"):
            info.update(
                ID="random" if label == "random-id" else "other",
                Name="host测试",
                DockerRootDir="/var/lib/containers/storage/",
                Driver="overlay",
                Rootless=label != "rootless-changed",
                OSType="linux",
                Architecture="amd64",
            )
        if label == "other-endpoint":
            route["Id"] = 3
        if label == "no-component":
            version["Components"] = []
        if label == "missing-tls":
            del route["TLSConfig"]["TLS"]
        if label == "invalid-root":
            info["DockerRootDir"] = "/var/../storage"
        if label == "missing-host":
            del info["Name"]
        if label == "reserved-docker-id":
            info["ID"] = "podman-compat-v1:spoof"

        async def read(method, path, **kwargs):
            assert method == "GET" and path in (
                "/api/endpoints/4/docker/version",
                "/api/endpoints/4",
            )
            if label == "denied":
                raise ValueError("fixture denied")
            return version if path.endswith("/version") else route

        adapter = SimpleNamespace(
            _runtime_base_url=lambda: "https://fixture.invalid/prefix",
            _runtime_endpoint_id=lambda: 4,
            _request_json=read,
        )
        try:
            identity = await portainer_identity.read(adapter, {"endpoint_id": 4}, info)
        except ValueError:
            identity = None
        out.append(
            dict(
                label=label, info=info, route=route, version=version, identity=identity
            )
        )
    assert out[1]["identity"] == out[2]["identity"] != out[3]["identity"]
    print(json.dumps(out))


asyncio.run(main())
