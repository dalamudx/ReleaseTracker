"""Build the released review from two actual isolated DinD container inspections."""
import json
from unittest.mock import patch
from urllib.parse import urlsplit

import docker
import requests
from releasetracker.executors.docker import DockerRuntimeAdapter
from releasetracker.models import ExecutorSnapshot
from releasetracker.services.recovery_diff import build_review, capture_current
from types import SimpleNamespace
from releasetracker.services.deployment_diff import live_state, protected_state
from releasetracker.services.recovery_diff import project


async def save_review(store, db, root):
    await db.execute("UPDATE runtime_connections SET config=? WHERE id=1", (json.dumps({'socket': (root / 'socket').read_text()}),))
    await db.commit()
    executor = await store.get_executor_config(1)
    conn = await store.get_runtime_connection(1)
    daemon = (root / 'daemon').read_text().strip()
    def send(session, request, **kwargs):
        route = urlsplit(request.url).path
        assert request.method == 'GET'
        if route.endswith('/info'):
            data = {'ID': daemon}
        else:
            assert any(route.endswith(f'/containers/{key}/json') for key in ('fixture', inspect['Id'])), route
            data = inspect
        resp = requests.Response()
        resp.request, resp.url, resp.status_code = request, request.url, 200
        resp.headers['Content-Type'] = 'application/json'
        resp._content = json.dumps(data).encode()
        return resp
    with patch.object(requests.Session, 'send', send):
        client = docker.DockerClient(base_url='http://fixture.invalid:2375', version='1.41')
        adapter = DockerRuntimeAdapter(conn, client=client)
        try:
            inspect = json.loads((root / 'old.json').read_text())[0]
            saved = await capture_current(adapter, executor.target_ref)
            (root / 'saved.json').write_text(json.dumps(saved))
            sid = await store.create_executor_snapshot(ExecutorSnapshot(executor_id=1, snapshot_data=saved, trigger='pre_update', image_at_capture=saved['image']))
            snapshot = await store.get_executor_snapshot_by_id(1, sid)
            inspect = json.loads((root / 'new.json').read_text())[0]
            assert inspect['Id'] != saved['container_id']
            await db.execute("UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=1", (inspect['Id'],))
            await db.commit()
            executor = await store.get_executor_config(1)
            await adapter.validate_snapshot(executor.target_ref, saved)
            current = await capture_current(adapter, executor.target_ref)
            observed, _ = project(current, adapter=adapter)
            observed['create_config']['image'] = current['image']
            key = SimpleNamespace(system_key_manager=SimpleNamespace(jwt_secret='fixture'))
            (root / 'admission-state').write_text(protected_state(key, live_state(current, observed)))
            diff = await build_review(store, executor, adapter, snapshot)
            assert diff['review_fingerprint'] and diff['lines'] and 'private-' not in json.dumps(diff)
            (root / 'docker-review.json').write_text(json.dumps({'id': sid, 'diff': diff}))
            rows = json.loads((root / 'compose.json').read_text())
            containers = [docker.models.containers.Container(attrs=row, client=client) for row in rows]
            ref = {'mode': 'docker_compose', 'project': 'review'}
            with patch.object(docker.models.containers.ContainerCollection, 'list', return_value=containers):
                group = await capture_current(adapter, ref)
            members = group['snapshots']
            names = [item['container_name'] for item in members]
            assert names == ['review-worker-1', 'review-api-1', 'review-api-2'], names
            observed, _ = project(group, adapter=adapter)
            for item in members:
                observed['containers'][item['container_name']]['create_config']['image'] = item['image']
            (root / 'compose-state').write_text(protected_state(key, live_state(group, observed)))
        finally:
            await adapter.close()
            client.close()
