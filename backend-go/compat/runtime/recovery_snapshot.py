"""Persist generic snapshots through the released store. No cluster or remote mutation."""

import asyncio
import json
import os
from releasetracker.models import ExecutorSnapshot
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.services.snapshot_integrity import (
    verify_snapshot_integrity,
    SnapshotIntegrityError,
)
from releasetracker.storage.sqlite import SQLiteStorage


async def main():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        db = await store._get_connection()
        if os.getenv("RT_READ_GO_SSH_SNAPSHOT") == "1":
            from releasetracker.services.ssh_compose_snapshot import load_snapshot

            fixture = json.loads(
                database_path().with_name("ssh-snapshot.json").read_text()
            )
            expected = fixture["payload"] | {"origin": "Go fixture"}
            assert await load_snapshot(store, 1, fixture["id"]) == expected
            print(
                "Released SSH loader verified and decrypted the Go envelope, including original file bytes."
            )
            return
        out = []
        for label in (
            "encrypted",
            "plaintext",
            "legacy",
            "partial",
            "size",
            "digest",
            "format",
            "ciphertext",
            "foreign",
        ):
            data = {
                "runtime_type": "kubernetes",
                "mode": "kubernetes_workload",
                "namespace": "fixture",
                "kind": "Deployment",
                "name": "fixture",
                "value": "é汉字💧\u007f\n<>&",
                "large": 2**88,
                "float": [-0.0, 1e-5, 1e17],
                "nested": {"b": True, "a": None},
            }
            sid = await store.create_executor_snapshot(
                ExecutorSnapshot(
                    executor_id=1, snapshot_data=data, trigger="pre_update", locked=True
                )
            )
            executor = 1
            raw = (
                await (
                    await db.execute(
                        "SELECT snapshot_data FROM executor_snapshots WHERE id=?",
                        (sid,),
                    )
                ).fetchone()
            )[0]
            assert json.loads(raw)["kind"] == "executor_encrypted_v1"
            if label == "plaintext":
                await db.execute(
                    "UPDATE executor_snapshots SET snapshot_data=? WHERE id=?",
                    (json.dumps(data, indent=2), sid),
                )
            elif label == "ciphertext":
                await db.execute(
                    "UPDATE executor_snapshots SET snapshot_data=? WHERE id=?",
                    (
                        json.dumps(
                            {"kind": "executor_encrypted_v1", "secret": "broken"}
                        ),
                        sid,
                    ),
                )
            elif label == "foreign":
                executor = 2
            elif label in ("legacy", "partial", "size", "digest", "format"):
                assignment = {
                    "legacy": "snapshot_format_version=NULL,snapshot_sha256=NULL,snapshot_size_bytes=NULL",
                    "partial": "snapshot_size_bytes=NULL",
                    "size": "snapshot_size_bytes=snapshot_size_bytes+1",
                    "digest": "snapshot_sha256=lower(hex(zeroblob(32)))",
                    "format": "snapshot_format_version=2",
                }[label]
                await db.execute(
                    f"UPDATE executor_snapshots SET {assignment} WHERE id=?", (sid,)
                )
            await db.commit()
            snap = await store.get_executor_snapshot_by_id(executor, sid)
            try:
                verdict = verify_snapshot_integrity(snap) if snap else "missing"
            except SnapshotIntegrityError:
                verdict = "invalid"
            assert verdict == {
                "encrypted": "verified",
                "plaintext": "verified",
                "legacy": "legacy_unverified",
                "foreign": "missing",
            }.get(label, "invalid")
            out.append(dict(label=label, executor=executor, id=sid, state=verdict))
            if label == "ciphertext":
                # Keep startup preflight strict; the Go test injects this same corruption after opening.
                await db.execute(
                    "UPDATE executor_snapshots SET snapshot_data=? WHERE id=?",
                    (raw, sid),
                )
                await db.commit()
        from releasetracker.services.ssh_compose_snapshot import (
            save_snapshot,
            load_snapshot,
        )

        private = {
            "target": {"project": "owned"},
            "changes": [
                {
                    "path": "/owned/.env",
                    "before": "TAG=1\r\n# privé\r\n",
                    "after_sha256": "a" * 64,
                }
            ],
            "previous_images": {"b": "fixture:1"},
        }
        sid = await save_snapshot(store, 1, None, private)
        assert await load_snapshot(store, 1, sid) == private
        database_path().with_name("ssh-snapshot.json").write_text(
            json.dumps({"id": sid, "payload": private})
        )
        database_path().with_name("snapshots.json").write_text(json.dumps(out))
        print(
            "9 released snapshot reads: encrypted/legacy/plaintext/foreign and invalid metadata or ciphertext"
        )
    finally:
        await store.close()


asyncio.run(main())
