"""1.1.19 oracle for CLI operator commands, exit codes, side effects, and reset interoperability."""

import asyncio
from datetime import datetime, timezone
import io
import json
from pathlib import Path
import os
import secrets
import shutil
import sqlite3
import subprocess
import sys
from contextlib import redirect_stdout, redirect_stderr

from releasetracker import cli
from releasetracker.models import LoginRequest
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.auth import AuthService
from releasetracker.services.instance_backup import InstanceBackup
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage


def run_py_cli(argv, *, env_overrides=None, passwords=None):
    saved_env = {}
    if env_overrides:
        for k, v in env_overrides.items():
            saved_env[k] = os.environ.get(k)
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
    orig_getpass = cli.getpass.getpass
    if passwords is not None:
        it = iter(passwords)
        cli.getpass.getpass = lambda _prompt="": next(it)
    out, err = io.StringIO(), io.StringIO()
    code = 0
    try:
        with redirect_stdout(out), redirect_stderr(err):
            code = cli.main(argv)
    except SystemExit as exc:
        code = int(exc.code) if isinstance(exc.code, int) else 1
    finally:
        cli.getpass.getpass = orig_getpass
        for k, v in saved_env.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
    return code, out.getvalue(), err.getvalue()


async def main():
    root = Path("/replay")
    if len(sys.argv) > 1 and sys.argv[1] == "--verify-go-reset":
        meta = json.loads((root / "cli_meta.json").read_text())
        work = Path("/tmp/verify-reset")
        work.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(root / "go_reset.db", work / "releases.db")
        shutil.copyfile(root / "system-secrets.json", work / "system-secrets.json")
        keys = SystemKeyManager(work / "system-secrets.json")
        await keys.initialize()
        store = SQLiteStorage(str(work / "releases.db"), keys)
        try:
            await store.initialize()
            assert not await store.is_admin_password_reset_required()
            auth = AuthService(store, keys)
            user, pair = await auth.login(
                LoginRequest(username="admin", password=meta["reset_password"])
            )
            assert user.username == "admin" and pair.access_token
            print("1.1.19 logged in with Go-reset admin password cleanly")
        finally:
            await store.close()
        return

    assert not database_path().exists()
    subprocess.run(
        ["/app/backend/scripts/docker-entrypoint.sh", "migrate"],
        capture_output=True,
        check=True,
    )
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        await store.set_setting("system.worker_poll_seconds", "9")
        auth = AuthService(store, keys)
        await auth.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        # Mark admin reset required to test clearing on reset-admin-password.
        await store.mark_admin_password_reset_required(admin.id)

        # Create clean 1.1.19 backup archive BEFORE injecting orphan row.
        bk = InstanceBackup(store, keys)
        archive = await bk.create(retain=7)
        shutil.copyfile(archive, root / archive.name)
    finally:
        await store.close()

    # Inject a deleted-parent historical orphan row (with FK off) for audit/prune parity.
    now_iso = datetime.now(timezone.utc).replace(microsecond=0).isoformat()
    with sqlite3.connect(database_path()) as conn:
        conn.execute("PRAGMA foreign_keys=OFF")
        conn.execute(
            "INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,created_at) VALUES(999,88888,'manual','success',?,?)",
            (now_iso, now_iso),
        )
        conn.commit()

    # Snapshot clean base DB + keys for Go to replay identically.
    with sqlite3.connect(database_path()) as src, sqlite3.connect(root / "releases.db") as dst:
        src.backup(dst)
    shutil.copyfile(system_secrets_path(), root / "system-secrets.json")

    expected_codes = {}
    import_token = "0123456789abcdef0123456789abcdef01234567"
    import_env = {
        "RELEASETRACKER_MUTATION_CONCURRENCY": "3",
        "RELEASETRACKER_WORKER_POLL_SECONDS": "5",
        "RELEASETRACKER_PRE_MIGRATION_BACKUP": "0",
        "FORWARDED_ALLOW_IPS": "10.0.0.1,10.0.0.0/24",
        "RELEASETRACKER_METRICS_TOKEN": import_token,
    }
    reset_pw = "go-cli-oracle-reset-" + secrets.token_hex(6)

    # 1. audit/prune on main copy
    expected_codes["audit-orphan"], _, _ = run_py_cli(["audit-database"])
    expected_codes["prune-dry-run"], dry_out, _ = run_py_cli(["prune-orphans", "--dry-run"])
    dry_counts = json.loads(dry_out)["affected_rows"]
    expected_codes["prune-unconfirmed"], _, _ = run_py_cli(["prune-orphans"])
    expected_codes["prune-confirmed"], _, _ = run_py_cli(["prune-orphans", "--confirm-stopped"])
    expected_codes["audit-clean"], _, _ = run_py_cli(["audit-database"])

    # 2. import-legacy-settings (runs in thread because cli.main calls asyncio.run internally)
    expected_codes["import-legacy-once"], _, _ = await asyncio.to_thread(
        run_py_cli, ["import-legacy-settings"], env_overrides=import_env
    )
    import_values = {}
    with sqlite3.connect(database_path()) as conn:
        for k in (
            "system.mutation_concurrency",
            "system.worker_poll_seconds",
            "system.pre_migration_backup",
            "system.forwarded_allow_ips",
            "system.metrics_token_digest",
            "system.legacy_policy_imported",
        ):
            row = conn.execute("SELECT value FROM settings WHERE key=?", (k,)).fetchone()
            import_values[k] = row[0]

    # 3. inspect/restore/acknowledge
    expected_codes["inspect-backup"], _, _ = await asyncio.to_thread(
        run_py_cli, ["inspect-backup", str(root / archive.name)]
    )
    dest = Path("/tmp/py-cli-restored")
    expected_codes["restore-unconfirmed"], _, _ = await asyncio.to_thread(
        run_py_cli, ["restore-backup", str(root / archive.name), "--destination", str(dest)]
    )
    expected_codes["restore-confirmed"], _, _ = await asyncio.to_thread(
        run_py_cli,
        ["restore-backup", str(root / archive.name), "--destination", str(dest), "--confirm-stopped"],
    )
    orig_db_fn = cli.paths.database_path
    try:
        cli.paths.database_path = lambda: dest / "releases.db"
        expected_codes["ack-unconfirmed"], _, _ = run_py_cli(["acknowledge-restore"])
        expected_codes["ack-confirmed"], _, _ = run_py_cli(["acknowledge-restore", "--confirm-reviewed"])
    finally:
        cli.paths.database_path = orig_db_fn

    # 4. pre-migration-backup / recover-online-restore / legacy override / reset-admin-password
    with sqlite3.connect(database_path()) as conn:
        conn.execute("UPDATE settings SET value='true' WHERE key='system.pre_migration_backup'")
        conn.commit()
    expected_codes["pre-mig-noop"], _, _ = run_py_cli(["pre-migration-backup"])
    expected_codes["recover-noop"], _, _ = run_py_cli(["recover-online-restore"])
    expected_codes["legacy-override-rejected"], _, _ = run_py_cli(
        ["audit-database"], env_overrides={"RELEASETRACKER_DB_PATH": "/other/releases.db"}
    )
    expected_codes["reset-admin-ok"], _, _ = await asyncio.to_thread(
        run_py_cli, ["reset-admin-password"], passwords=[reset_pw, reset_pw]
    )

    (root / "cli_meta.json").write_text(
        json.dumps(
            dict(
                legacy_zip=archive.name,
                import_env=import_env,
                expected_codes=expected_codes,
                import_values=import_values,
                dry_run_counts=dry_counts,
                reset_password=reset_pw,
            ),
            ensure_ascii=False,
        )
    )


asyncio.run(main())
