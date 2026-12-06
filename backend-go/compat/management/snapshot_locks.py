"""Replay snapshot retention locks, without a worker or runtime connection."""

import asyncio
from datetime import datetime, timezone
import json
from pathlib import Path
import secrets
import shutil
import subprocess
from types import SimpleNamespace

import httpx
from fastapi import FastAPI
from releasetracker.config import normalize_executor_target_ref
from releasetracker.models import Credential, ExecutorSnapshot, LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.routers import executors
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.deployment_plan import MARKER_KEYS
from releasetracker.services.podman_target_lineage import snapshot_binding, target_fingerprint
from releasetracker.services.snapshot_service import SnapshotService
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.executor_snapshot_crypto import encrypt as encrypt_snapshot
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    root = Path("/replay")
    assert not database_path().exists()
    subprocess.run(["/app/backend/scripts/docker-entrypoint.sh", "migrate"], check=True, capture_output=True)
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        await store.create_credential(Credential(name="fixture-proof", type="github", token="synthetic-pair-proof"))
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        user = await store.get_user_by_username("admin")
        secret = secrets.token_urlsafe(32)
        await store.update_user_password(user.id, pwd_context.hash(secret))
        _, token = await auth.login(LoginRequest(username="admin", password=secret))
        (root / "access").write_text(token.access_token)
        db = await store._get_connection()
        await db.execute("INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'fixture','2026-01-01','2026-01-01')")
        await db.execute("INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(1,1,'fixture','container',?,'2026-01-01','2026-01-01')", (json.dumps({"registry": "registry.invalid", "image": "nginx", "release_channels": [{"release_channel_key": "stable", "name": "stable", "type": "release"}]}),))
        targets = {
            "docker": {"mode": "container", "container_name": "fixture"},
            "ssh": {"mode": "ssh_compose", "project": "fixture", "working_dir": "/fixture", "config_files": ["compose.yml"], "tool": "docker_compose"},
            "kubernetes": {"mode": "kubernetes_workload", "namespace": "fixture", "kind": "Deployment", "name": "fixture"},
        }
        for eid, kind in [(1, "docker"), (2, "ssh"), (3, "kubernetes")]:
            config = {"socket": "unix:///not-mounted/docker.sock"} if kind == "docker" else {}
            await db.execute("INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(?,?,?,?,'2026-01-01','2026-01-01')", (eid, f"fixture-{eid}", kind, json.dumps(config)))
            target = normalize_executor_target_ref(targets[kind], runtime_type=kind)
            await db.execute("INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(?,?,?,?,'fixture','manual',?,'2026-01-01','2026-01-01')", (eid, f"fixture-{eid}", kind, eid, json.dumps(target)))
            if kind in {"ssh", "kubernetes"}:
                await db.execute("INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(?,'web',1,'stable','2026-01-01','2026-01-01')", (eid,))
            else:
                await db.execute("UPDATE executors SET tracker_source_id=1,channel_name='stable' WHERE id=?", (eid,))
            await db.execute("INSERT INTO executor_snapshots(id,executor_id,locked,snapshot_data,created_at,updated_at) VALUES(?,?,0,'{}','2026-01-01','2026-01-01')", (eid * 10, eid))
        await db.commit()
        private = {"nested": {"api_token": "private-one"}, "environment": ["DB_PASSWORD=private-two", "PUBLIC=visible"], "large": 9007199254740993}
        for eid, data in [
            (1, private),
            (2, {**encrypt_snapshot(store, private), "kind": "ssh_compose_encrypted_v1"}),
            (3, {"mode": "helm_release", "helm_configuration": {"custom": "private-values"}, "release": "private-release", "resources": [{"kind": "Secret", "stringData": {"custom": "private-resource"}}], "values": {"entry": {"secret": True, "custom": "private-field"}}}),
            (1, private),
        ]:
            await store.create_executor_snapshot(ExecutorSnapshot(executor_id=eid, snapshot_data=data, created_at=datetime(2026, 1, 2, tzinfo=timezone.utc), updated_at=datetime(2026, 1, 2, tzinfo=timezone.utc)))
        await db.execute("UPDATE executor_snapshots SET snapshot_sha256=? WHERE id=31", ("0" * 64,))
        await db.execute("INSERT INTO executor_snapshots(executor_id,snapshot_data,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) SELECT executor_id,snapshot_data,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at FROM executor_snapshots WHERE id=34")
        await db.execute("INSERT INTO executor_snapshots(executor_id,snapshot_data,snapshot_format_version,created_at,updated_at) VALUES(1,'{}',1,'2026-01-01','2026-01-01')")
        await db.commit()
        valid = {'runtime_type': 'docker', 'image': 'nginx:1', 'container_name': '/fixture', 'container_id': 'a' * 64, 'create_config': {'image': 'nginx:1', 'name': 'fixture'}}
        await store.create_executor_snapshot(ExecutorSnapshot(executor_id=1, snapshot_data=valid, created_at=datetime(2025, 1, 1, tzinfo=timezone.utc), updated_at=datetime(2025, 1, 1, tzinfo=timezone.utc)))
        valid_id = (await (await db.execute('SELECT max(id) FROM executor_snapshots')).fetchone())[0]
        await db.execute("INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) SELECT 4,'fixture-podman','podman',config,created_at,updated_at FROM runtime_connections WHERE id=1")
        await db.execute("INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,update_mode,target_ref,created_at,updated_at) SELECT 4,'fixture-podman','podman',4,tracker_name,tracker_source_id,channel_name,update_mode,target_ref,created_at,updated_at FROM executors WHERE id=1")
        await db.commit()
        markers = dict(zip(MARKER_KEYS, ['installation', 'executor:4', '1']))
        if (root / 'saved.json').exists():
            valid = json.loads((root / 'saved.json').read_text())
        lineage = await store.podman_lineage.establish(executor_id=4, target_id='executor:4', mode='container', target_fingerprint=target_fingerprint('container', targets['docker']), members=[{'name': 'fixture', 'container_id': valid['container_id'], 'markers': markers}])
        podman = dict(valid, runtime_type='podman', podman_target_lineage=snapshot_binding(lineage))
        podman_ids = []
        for data in [podman, dict(podman, podman_target_lineage=None), dict(podman, pod_id='fixture-pod')]:
            await store.create_executor_snapshot(ExecutorSnapshot(executor_id=4, snapshot_data=data))
            podman_ids.append((await (await db.execute('SELECT max(id) FROM executor_snapshots')).fetchone())[0])
        if Path('/docker_review_oracle.py').is_file():
            import sys
            sys.path.insert(0, '/')
            from docker_review_oracle import save_review
            await save_review(store, db, root)
            await db.execute('VACUUM INTO ?', (str(root / 'releases.db'),))
            shutil.copyfile(system_secrets_path(), root / 'system-secrets.json')
            return
        if (root / 'current.json').is_file():
            from unittest.mock import AsyncMock
            from releasetracker.services.recovery_diff import build_review
            live = json.loads((root / 'current.json').read_text())
            assert live['container_id'] != valid['container_id']
            await store.podman_lineage.transition(executor_id=4, expected_generation=1, expected_members=lineage['members'], new_members=[dict(lineage['members'][0], container_id=live['container_id'])], executor_run_id=1)
            await db.execute("UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=4", (live['container_id'],))
            await db.execute('UPDATE runtime_connections SET config=? WHERE id=4', (json.dumps({'socket': (root / 'socket').read_text()}),))
            await db.commit()
            snapshot = await store.get_executor_snapshot_by_id(4, podman_ids[0])
            review = await build_review(store, await store.get_executor_config(4), SimpleNamespace(capture_snapshot=AsyncMock(return_value=live)), snapshot)
            assert review['review_fingerprint'] and review['lines'] and 'private-' not in json.dumps(review)
            (root / 'review.json').write_text(json.dumps({'diff': review, 'id': podman_ids[0]}))
            await db.execute('VACUUM INTO ?', (str(root / 'releases.db'),))
            shutil.copyfile(system_secrets_path(), root / 'system-secrets.json')
            return
        await db.execute("VACUUM INTO ?", (str(root / "releases.db"),))
        shutil.copyfile(system_secrets_path(), root / "system-secrets.json")
        # Simulate corruption after successful startup; the initial paired database remains valid.
        await db.execute("UPDATE executor_snapshots SET snapshot_data=? WHERE id=35", (json.dumps({"kind": "executor_encrypted_v1", "secret": "private-bad-ciphertext"}),))
        await db.commit()
        app = FastAPI()
        app.include_router(executors.router)
        app.state.storage = store
        app.state.system_key_manager = keys
        app.state.executor_scheduler = SimpleNamespace(snapshot_service=SnapshotService(store))
        cases = []
        requests = [
            ("1", "10", "lock", "anonymous", 401),
            ("1", "10", "lock", "no-csrf", 403),
            ("1", "10", "lock", "bearer", 200),
            ("1", "10", "lock", "bearer", 200),
            ("1", "10", "unlock", "bearer", 200),
            ("1", "10", "unlock", "bearer", 200),
            ("2", "20", "lock", "bearer", 200),
            ("2", "20", "unlock", "bearer", 409),
            ("2", "999", "unlock", "bearer", 409),
            ("2", "999", "lock", "bearer", 404),
            ("3", "30", "lock", "bearer", 200),
            ("3", "30", "unlock", "bearer", 200),
            ("3", "10", "lock", "bearer", 404),
            ("999", "10", "lock", "bearer", 404),
            ("1", "-1", "lock", "bearer", 404),
            ("bad", "bad", "lock", "bearer", 422),
            ("1.0", "10.0", "lock", "bearer", 200),
            ("1", "10", "unlock", "revoked", 401),
        ]
        requests = [("POST", f"/api/executors/{eid}/snapshots/{sid}/{action}", mode, expected) for eid, sid, action, mode, expected in requests]
        reads = [
            ("/api/executors/1/snapshots", "bearer", 200),
            ("/api/executors/1/snapshots?page=2&page_size=1", "bearer", 200),
            ("/api/executors/1/snapshots?page=999&page_size=1", "bearer", 200),
            ("/api/executors/1/snapshots?page=0", "bearer", 422),
            ("/api/executors/1/snapshots?page_size=0", "bearer", 422),
            ("/api/executors/1/snapshots?page_size=101", "bearer", 422),
            ("/api/executors/1/snapshots?page=bad", "bearer", 422),
            ("/api/executors/1/snapshots?page=bad&page_size=bad", "bearer", 422),
            ("/api/executors/999/snapshots", "bearer", 404),
            ("/api/executors/bad/snapshots", "bearer", 422),
            ("/api/executors/1/snapshots", "anonymous", 401),
            ("/api/executors/1/snapshots", "cookie", 200),
        ]
        for row in await (await db.execute("SELECT id,executor_id FROM executor_snapshots ORDER BY id")).fetchall():
            reads.append((f"/api/executors/{row[1]}/snapshots/{row[0]}", "bearer", 200))
        reads.extend([
            ("/api/executors/3/snapshots/10", "bearer", 404),
            ("/api/executors/1/snapshots/999", "bearer", 404),
            ("/api/executors/bad/snapshots/bad", "bearer", 422),
        ])
        requests = [("GET", path, mode, expected) for path, mode, expected in reads] + requests + [("GET", "/api/executors/1/snapshots", "revoked", 401)]
        async with httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://fixture") as client:
            # Snapshot 31 contains a deliberately mismatched digest. Inspecting it needs no engine.
            response = await client.post('/api/executors/1/rollback/preview', json={'snapshot_id': 31, 'include_diff': True}, headers={'Authorization': 'Bearer ' + token.access_token})
            assert response.status_code == 200 and response.json()['snapshot_valid'] is False
            (root / 'invalid-engine-preview.json').write_text(response.text)
            rows = await (await db.execute('SELECT id,locked FROM executor_snapshots ORDER BY id')).fetchall()
            for eid, sid, include, expected_valid in [(1, valid_id, False, True), (1, valid_id, True, False), (1, 34, False, False), (4, podman_ids[0], False, True), (4, podman_ids[0], True, False), (4, podman_ids[1], False, False), (4, podman_ids[2], False, False)]:
                body = {'snapshot_id': sid, 'include_diff': include}
                url = f'/api/executors/{eid}/rollback/preview'
                response = await client.post(url, json=body, headers={'Authorization': 'Bearer ' + token.access_token})
                assert response.status_code == 200 and response.json()['snapshot_valid'] is expected_valid
                cases.append(dict(method='POST', url=url, mode='bearer', input=body, code=200, body=response.json(), locks=[list(row) for row in rows]))
            for method, path, mode, expected in requests:
                if mode == "revoked":
                    await db.execute("DELETE FROM sessions")
                    await db.commit()
                headers = {}
                if mode in {"no-csrf", "cookie"}:
                    headers["Cookie"] = "releasetracker-access=" + token.access_token
                elif mode != "anonymous":
                    headers["Authorization"] = "Bearer " + token.access_token
                response = await client.request(method, path, headers=headers)
                assert response.status_code == expected, (path, response.status_code, response.text)
                rows = await (await db.execute("SELECT id,locked FROM executor_snapshots ORDER BY id")).fetchall()
                cases.append(dict(method=method, url=path, mode=mode, code=response.status_code, body=response.json(), locks=[list(row) for row in rows]))
        (root / "snapshot-locks.json").write_text(json.dumps(cases))
        assert (await (await db.execute("SELECT count(*) FROM tasks")).fetchone())[0] == 0
        print(f"{len(cases)} released snapshot lock HTTP responses; no runtime requests or tasks")
    finally:
        await store.close()


asyncio.run(main())
