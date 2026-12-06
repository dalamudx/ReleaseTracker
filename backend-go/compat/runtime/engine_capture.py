"""Capture 1.1.19 recovery configuration using SDK inspect responses, never a daemon."""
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
from releasetracker.services.recovery_diff import capture_current


async def main():
    rows = []
    cid = 'a' * 64
    ref = {'mode': 'container', 'container_id': cid, 'container_name': 'fixture'}
    mount = {'Type': 'volume', 'Name': 'fixture-volume', 'Destination': '/data', 'RW': False}
    published = {'80/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '49123'}]}
    for kind, client_type, adapter_type in [('docker', docker.DockerClient, DockerRuntimeAdapter), ('podman', podman.PodmanClient, PodmanRuntimeAdapter)]:
        for name, host, mounts, ports, valid in [
            ('plain', {}, [], {}, True),
            ('anonymous', {}, [mount], {}, True),
            ('anonymous-explicit', {'Mounts': [{'Type': 'volume', 'Target': '/data'}]}, [mount], {}, True),
            ('anonymous-missing', {'Mounts': [{'Type': 'volume', 'Target': '/data'}]}, [], {}, False),
            ('explicit-bind', {'Binds': ['/src:/data:ro']}, [mount], {}, True),
            ('allocated-port', {'PortBindings': {'80/tcp': [{'HostIp': '127.0.0.1', 'HostPort': '0'}]}}, [], published, True),
            ('wrong-port-ip', {'PortBindings': {'80/tcp': [{'HostIp': '::1', 'HostPort': '0'}]}}, [], published, False),
            ('publish-all', {'PublishAllPorts': True}, [], published, True),
        ]:
            container = {'Id': cid, 'Name': '/fixture', 'Image': 'sha256:' + 'b' * 64, 'Config': {'Image': 'nginx:1', 'Env': ['A=fixture']}, 'HostConfig': host, 'Mounts': mounts, 'NetworkSettings': {'Ports': ports}}
            def send(session, request, **kwargs):
                route = urlsplit(request.url).path
                assert request.method == 'GET'
                if route.endswith('/info'):
                    data = {'ID': 'fixture-daemon'}
                elif route.endswith('/containers/' + cid + '/json'):
                    data = container
                else:
                    raise AssertionError('unexpected SDK route: ' + route)
                resp = requests.Response()
                resp.request, resp.url, resp.status_code = request, request.url, 200
                resp.headers['Content-Type'] = 'application/json'
                resp._content = json.dumps(data).encode()
                return resp
            with patch.object(requests.Session, 'send', send):
                client = client_type(base_url='http://fixture.invalid:2375', version='1.41' if kind == 'docker' else '4.0.0')
                config = RuntimeConnectionConfig(name='fixture', type=kind, config={'socket': 'tcp://fixture.invalid:2375'})
                adapter = adapter_type(config, client=client)
                try:
                    snapshot = await capture_current(adapter, ref)
                except ValueError:
                    if valid:
                        raise
                    snapshot = None
                finally:
                    await adapter.close()
                    client.close()
                assert (snapshot is not None) == valid, (kind, name)
                if valid:
                    assert snapshot['recovery_evidence']['image_id'] == container['Image']
                rows.append(dict(kind=kind, name=name, container=container, snapshot=snapshot))
    print(json.dumps(rows))


asyncio.run(main())
