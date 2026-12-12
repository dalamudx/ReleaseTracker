"""Replay actual native inspection responses through the 1.1.19 SDK, without a socket."""
import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from urllib.parse import urlsplit

import podman
import requests
from releasetracker.config import RuntimeConnectionConfig
from releasetracker.executors.podman import PodmanRuntimeAdapter
from releasetracker.services.deployment_diff import live_state, protected_state
from releasetracker.services.recovery_diff import capture_current, project


def load(name):
    return json.loads((Path('/replay') / (name + '.json')).read_text())


async def main():
    listed, pod = load('list'), load('pod')
    routes = {'info': load('info'), 'containers/json': listed, f"pods/{pod['Id']}/json": pod}
    for row in listed:
        c = load(row['Id'])
        for key in (c['Id'], c['Name']):
            routes[f'containers/{key}/json'] = c
    seen = set()

    def send(session, request, **kwargs):
        path = urlsplit(request.url).path.split('/libpod/')[-1]
        assert request.method == 'GET' and path in routes, path
        seen.add(path)
        resp = requests.Response()
        resp.request, resp.url, resp.status_code = request, request.url, 200
        resp.headers['Content-Type'] = 'application/json'
        resp._content = json.dumps(routes[path]).encode()
        return resp

    with patch.object(requests.Session, 'send', send):
        client = podman.PodmanClient(base_url='http://fixture.invalid:2375', version='4.0.0')
        config = RuntimeConnectionConfig(name='fixture', type='podman', config={'socket': 'tcp://fixture.invalid:2375'})
        adapter = PodmanRuntimeAdapter(config, client=client)
        try:
            ref = {'mode': 'docker_compose', 'project': 'review'}
            key = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'))

            async def sample():
                snap = await capture_current(adapter, ref)
                observed, _ = project(snap, adapter=adapter)
                members = []
                for row in snap['snapshots']:
                    name = row['container_name']
                    observed['containers'][name]['create_config']['image'] = row['image']
                    members.append({'name': name, 'id': row['container_id'], 'relation': row['pod_relation_payload']})
                return members, live_state(snap, observed)

            pod['SharedNamespaces'] = sorted(pod['SharedNamespaces'])
            members, state = await sample()
            assert f"pods/{pod['Id']}/json" in seen
            # Hold every inspect field fixed except the order returned by libpod.
            orders = {tuple(json.loads(line)) for line in Path('/replay/orders').read_text().splitlines()}
            states = set()
            for order in sorted(orders):
                pod['SharedNamespaces'] = list(order)
                _, released = await sample()
                states.add(protected_state(key, released))
            assert len(states) == len(orders)
            print(json.dumps({'members': members, 'state': state, 'canonical_hash': protected_state(key, state),
                              'distinct_states': len(states)}))
        finally:
            await adapter.close()
            client.close()


asyncio.run(main())
