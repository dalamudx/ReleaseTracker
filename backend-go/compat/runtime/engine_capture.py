"""Capture 1.1.19 recovery configuration using SDK inspect responses, never a daemon."""
import asyncio
import json
from pathlib import Path
from unittest.mock import patch
from urllib.parse import urlsplit

import docker
import podman
import requests
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.docker import DockerRuntimeAdapter
from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.services.recovery_diff import capture_current
from types import SimpleNamespace
from releasetracker.services.deployment_diff import live_state, protected_state
from releasetracker.services.recovery_diff import project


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
            ('configuration', {'ReadonlyRootfs': True, 'PidsLimit': -1, 'MemorySwappiness': 0, 'MemorySwap': -1, 'MaskedPaths': [], 'CpuQuota': -1, 'Memory': 9007199254740993, 'Dns': ['192.0.2.2'], 'Ulimits': [{'Name': 'nofile', 'Hard': 100, 'Soft': 90}], 'Init': False}, [], {}, True),
            ('native-options', {'Binds': ['/srv/config:config:ro,Z,rslave', 'data:/data:rw,z', 'cache:/cache'], 'Ulimits': [{'Name': 'RLIMIT_NOFILE', 'Hard': 512, 'Soft': 128}], 'Runtime': 'crun', 'ReadonlyPaths': ['/proc/sys'], 'LogConfig': {'Type': 'journald', 'Config': {'options': {'size': '1m'}}, 'Tag': 'fixture'}}, [], {}, True),
            ('networks', {'NetworkMode': 'bridge'}, [], {}, True),
            *([('isolated-native', {}, [], {}, True)] if kind == 'podman' else []),
        ]:
            container = {'Id': cid, 'Name': '/fixture', 'Image': 'sha256:' + 'b' * 64, 'Config': {'Image': 'nginx:1', 'Env': ['A=fixture']}, 'HostConfig': host, 'Mounts': mounts, 'NetworkSettings': {'Ports': ports}}
            if name == 'isolated-native':
                container = json.loads(Path('/native.json').read_text())
                cid = container['Id']
                ref = {'mode': 'container', 'container_id': cid, 'container_name': 'fixture'}
            if name == 'native-options' and kind == 'podman':
                container.update(InfraId='fixture-infra', PodName='fixture-parent', create_infra='off', Share='IPC, net,ipc')
            if name == 'configuration':
                container['Config'].update(Cmd=['sleep', '10'], Entrypoint=[], Tty=False, OpenStdin=True, AttachStdin=False, StdinOnce=False, Labels={'a': 'fixture'}, User='101', Hostname='fixture', WorkingDir='/work', ExposedPorts={'8080/tcp': {}}, StopTimeout=0, Healthcheck={'Test': ['NONE']})
            if name == 'networks':
                container['NetworkSettings']['Networks'] = {'fixture': {'Aliases': ['z', cid[:12]], 'IPAMConfig': {'IPv4Address': '192.0.2.5'}}, '': {}}
            def send(session, request, **kwargs):
                route = urlsplit(request.url).path
                assert request.method == 'GET'
                if route.endswith('/info'):
                    data = json.loads(Path('/info.json').read_text()) if kind == 'podman' else {'ID': 'fixture-daemon'}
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
                native_create = None
                try:
                    snapshot = await capture_current(adapter, ref)
                    observed, _ = project(snapshot, adapter=adapter)
                    observed['create_config']['image'] = snapshot['image']
                    key = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'))
                    review_state = protected_state(key, live_state(snapshot, observed))
                    if name == 'isolated-native':
                        config = dict(snapshot['create_config'], image=snapshot['recovery_evidence']['image_id'])
                        _, native_create = adapter._podman_create_arguments(config, client=client)
                except ValueError:
                    if valid:
                        raise
                    snapshot = None
                finally:
                    await adapter.close()
                    client.close()
                assert (snapshot is not None) == valid, (kind, name)
                if valid:
                    assert snapshot['recovery_evidence']['image_id'].removeprefix('sha256:') == container['Image'].removeprefix('sha256:')
                rows.append(dict(kind=kind, name=name, container=container, snapshot=snapshot, native_create=native_create, state=review_state if valid else None))
    print(json.dumps(rows))


asyncio.run(main())
