# Python 1.1.19 release baseline

From the repository root, run `bash backend-go/compat/baseline/verify.sh | diff - backend-go/compat/baseline/release.json` (enable `set -o pipefail`). Requires Linux/amd64, Podman, skopeo, jq, Git, and writable `/data/temp`. Registry access is only needed to pull the pinned manifests. A private engine store is deleted on exit. The instances have no external network, host service sockets, or production volumes.

`release.json` records the OCI index, its linux/amd64 manifest, exact git commit, all 26 applied migrations and the hashes of every shipped static file. The probe also compares all Python source files and the entrypoint with `git archive` from the baseline. It checks actual live/ready/HTTP version on a fresh `migrate-and-serve`, copies the stopped synthetic database and keys, adds a sentinel to the copy and opens it with `serve`. The original CLI audits both stopped instances. Only public release metadata is printed, never keys, session tokens or DB rows. This is a baseline restart test, not the Go upgrade or the full state fixture.

Excluded local changes when freezing this release: `backend/pyproject.toml`, `backend/uv.lock`, `backend/src/releasetracker/storage/sqlite.py`, `backend/tests/test_auth.py`, `backend/tests/test_sqlite_task_connections.py`. No files from the working Python tree are mounted.
