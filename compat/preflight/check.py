"""Exercise the actual Go executable on read-only mounts of synthetic 1.1.19 data."""

from contextlib import closing
import json
from pathlib import Path
import shutil
import sqlite3
import sys
from time import monotonic, sleep
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

from cryptography.fernet import Fernet

ROOT = Path("/app/backend/data")
DB = "releases.db"
KEYS = "system-secrets.json"
CASES = {
    "paired": None,
    "restored": None,
    "expired_session": None,
    "inactive_user": None,
    "reset_required": None,
    "missing_db": "preview_files_unavailable",
    "missing_keys": "preview_files_unavailable",
    "wrong_keys": "preview_key_pair_unverified",
    "missing_column": "preview_schema_unsupported",
    "unknown_migration": "preview_schema_unsupported",
    "missing_migration": "preview_schema_unsupported",
    "fk": "preview_relations_invalid",
    "observation": "preview_relations_invalid",
    "wal": "preview_copy_not_frozen",
    "legacy_override": "legacy_path_conflict",
    "pending_rotation": "preview_keys_invalid",
    "no_ciphertext": "preview_key_pair_unverified",
}


def prepare():
    for name in CASES:
        d = Path("/cases") / name
        d.mkdir()
        source = ROOT / "restored-fixture" if name == "restored" else ROOT
        for filename in (DB, KEYS):
            shutil.copyfile(source / filename, d / filename)
        if name in ("missing_db", "missing_keys"):
            (d / (DB if name == "missing_db" else KEYS)).unlink()
        if name in ("wrong_keys", "pending_rotation"):
            path = d / KEYS
            keys = json.loads(path.read_bytes())
            keys[
                "encryption_key" if name == "wrong_keys" else "pending_encryption_key"
            ] = Fernet.generate_key().decode()
            path.write_text(json.dumps(keys))
        if name == "wal":
            (d / (DB + "-wal")).touch()
        sql = {
            "expired_session": "UPDATE sessions SET expires_at='2000-01-01T00:00:00'",
            "inactive_user": "UPDATE users SET status='inactive'",
            "reset_required": "INSERT OR REPLACE INTO settings VALUES('system.admin_password_reset_required','true','now')",
            "missing_column": "ALTER TABLE credentials DROP COLUMN description",
            "unknown_migration": "INSERT INTO schema_migrations VALUES('99999999999999')",
            "missing_migration": "DELETE FROM schema_migrations WHERE version=(SELECT MIN(version) FROM schema_migrations)",
            "fk": "UPDATE executor_service_bindings SET tracker_source_id=99999",
            "observation": "INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(101,1,'2000-01-01','success','2000-01-01'); INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state) SELECT id,101,1,'scope','{}','{}','{}',100,200,120,'waiting' FROM tasks WHERE approval_pending=1",
            "no_ciphertext": "DELETE FROM executor_snapshots",
        }
        if name in sql:
            with closing(sqlite3.connect(d / DB)) as con:
                con.executescript(sql[name])
                con.commit()
                if name == "observation":
                    assert con.execute("PRAGMA foreign_key_check").fetchone() is None


def identity_probe(name):
    v = json.loads(Path("/vectors/identity.json").read_bytes())
    token = v["access"]

    def check(headers, code, expected):
        request = Request("http://127.0.0.1:18080/api/auth/me", headers=headers)
        try:
            response = urlopen(request, timeout=2)
        except HTTPError as e:
            response = e
        with response:
            assert response.status == code and json.load(response) == expected, name
            assert not response.headers.get("Set-Cookie")
            if code == 401:
                assert response.headers["WWW-Authenticate"] == "Bearer"

    check({}, 401, {"detail": "Not authenticated"})
    errors = {
        "expired_session": "Session expired",
        "inactive_user": "Invalid token",
        "reset_required": "Administrator password reset is required",
        "restored": "Session expired or invalid",
    }
    if name in errors:
        check({"Authorization": "Bearer " + token}, 401, {"detail": errors[name]})
        return
    check({"Authorization": "Bearer " + token}, 200, v["me"])
    check({"Cookie": "releasetracker-access=" + token}, 200, v["me"])
    check(
        {
            "Cookie": "__Host-releasetracker-access="
            + token
            + "; releasetracker-access=unused"
        },
        200,
        v["me"],
    )
    check(
        {
            "Authorization": "Bearer not-a-valid-token",
            "Cookie": "releasetracker-access=" + token,
        },
        401,
        {"detail": "Invalid token"},
    )


def get(path):
    try:
        with urlopen("http://127.0.0.1:18080/api/health/" + path, timeout=1) as r:
            return r.status, json.load(r)
    except HTTPError as e:
        return e.code, json.load(e)


def probe(name):
    reason = CASES[name]
    deadline = monotonic() + 10
    while True:
        try:
            live = get("live")
            break
        except URLError:
            if monotonic() >= deadline:
                raise
            sleep(0.025)
    assert live == (200, {"status": "ok"})
    assert get("ready") == (
        (503, {"status": "unavailable"}) if reason else (200, {"status": "ok"})
    ), name
    if not reason:
        identity_probe(name)
    print(reason or "")


if sys.argv[1] == "prepare":
    prepare()
else:
    probe(sys.argv[1])
