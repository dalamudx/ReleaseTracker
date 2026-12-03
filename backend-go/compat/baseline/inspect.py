"""Run inside the isolated 1.1.19 container. Never emit database or key contents."""

import hashlib
import json
from pathlib import Path
import sqlite3
import sys
import time
from urllib.error import URLError
from urllib.request import urlopen

from releasetracker import __version__


def get(path):
    with urlopen("http://127.0.0.1:8000" + path, timeout=2) as resp:
        return resp.read()


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


assert sys.argv[1:] in (["empty"], ["existing"])
backend = Path("/app/backend")
source = Path("/baseline")
for _ in range(180):
    try:
        if json.loads(get("/api/health/ready")) == {"status": "ok"}:
            break
    except (URLError, TimeoutError):
        pass
    time.sleep(0.5)
else:
    raise RuntimeError("Isolated instance did not become ready")
assert json.loads(get("/api/health/live")) == {"status": "ok"}
version = (source / "VERSION").read_text().strip()
assert (
    version
    == __version__
    == json.loads(get("/openapi.json"))["info"]["version"]
    == "1.1.19"
)
assert b"<html" in get("/").lower()
for folder, pattern in [("src", "*.py"), ("dbmate/migrations", "*.sql")]:

    def filemap(root):
        return {
            str(p.relative_to(root)): sha(p) for p in (root / folder).rglob(pattern)
        }

    assert filemap(backend) == filemap(source / "backend"), folder
entry = Path("scripts/docker-entrypoint.sh")
assert sha(backend / entry) == sha(source / "backend" / entry)
with sqlite3.connect("file:/app/backend/data/releases.db?mode=ro", uri=True) as db:
    versions = [
        row[0]
        for row in db.execute("SELECT version FROM schema_migrations ORDER BY version")
    ]
    migrations = sorted(p.name for p in (backend / "dbmate/migrations").glob("*.sql"))
    assert (
        versions == [name.split("_")[0] for name in migrations] and len(versions) == 26
    )
    assert db.execute("PRAGMA foreign_key_check").fetchone() is None
    row = db.execute(
        "SELECT value FROM settings WHERE key='compat.baseline'"
    ).fetchone()
    assert row == (("synthetic",) if sys.argv[1] == "existing" else None)
static = backend / "static"
assets = {
    str(p.relative_to(static)): sha(p) for p in sorted(static.rglob("*")) if p.is_file()
}
assert "index.html" in assets and any(k.startswith("assets/") for k in assets)
print(
    json.dumps(
        {"version": version, "migrations": migrations, "frontend_sha256": assets},
        sort_keys=True,
    )
)
