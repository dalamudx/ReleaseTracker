# Go Backend Cutover, Handoff, and Rollback Runbook (Pre-release / RC)

> **Release Status**: Pre-release (RC / HOLD). Until every cutover blocker listed in `docs/operations/go-compatibility-signoff.md` (top-level background worker wiring and remaining management write routes) is signed off, **do not** switch production task queues to the Go image and **never** run Python and Go consumers concurrently against the same production database or queue.

## 1. Image and Paired Recovery-Point Inventory

### 1.1 Container Images (`linux/amd64`)

| Role | Image Reference / Build File | Key Verification Criteria |
|---|---|---|
| Rollback baseline (Python 1.1.19) | `reg.aoodc.com/dalamudx/releasetracker@sha256:b834576a9c161312cc0d145013e1f1eaf2aa2f94178097583f2225c054dbbe87` (pinned digest) | ~296.2 MB local size; 26 canonical migrations; retain locally for qualified binary rollback |
| Release Candidate (Pure Go RC) | `Dockerfile.go` (`linux/amd64` 4-stage build) | ~141.9 MB (~135.3 MiB, 52% smaller); zero `python`/`pip`/`uv`/`libpython*`/`*.pyc`; includes `dbmate 2.32.0`, `helm v3.17.3`, CA bundle & `tzdata`; `HEALTHCHECK ["CMD","/usr/local/bin/releasetracker","healthcheck"]` |

Zero-Python & runtime audit command for the RC image:

```bash
podman image inspect --format "{{.Architecture}} {{json .Config.Healthcheck}}" <go-rc-image>
podman run --rm --entrypoint /bin/sh <go-rc-image> -c '
  for b in python python3 pip pip3 uv; do ! command -v "$b" >/dev/null 2>&1; done
  test -z "$(find / -xdev \( -name "libpython*" -o -name "*.pyc" \) 2>/dev/null)"
  dbmate --version && helm version --short
'
```

### 1.2 Paired Recovery-Point Checklist

A verified paired recovery archive is mandatory before cutover (single ZIP archive binding DB snapshot + key material):

1. Fixed data directory `/app/backend/data` (retired `RELEASETRACKER_DB_PATH` must not point elsewhere):
   - `releases.db` (consistent WAL-checkpointed snapshot)
   - `system-secrets.json` (Fernet key ring + JWT signing keys)
2. Verify paired archive integrity and SHA-256 manifest:

```bash
releasetracker inspect-backup /app/backend/data/backups/<archive>.zip
```

## 2. Fresh Installation (Isolated / New Instance)

1. Prepare a `0700` persistent directory mounted at `/app/backend/data`:
   ```bash
   mkdir -m 700 -p /srv/releasetracker/data
   podman run -d --name releasetracker \
     -p 127.0.0.1:8000:8000 \
     -v /srv/releasetracker/data:/app/backend/data:Z \
     -e TZ=UTC \
     <go-rc-image> migrate-and-serve
   ```
2. Verify the non-Python healthcheck and inspect bootstrap admin password from startup logs:
   ```bash
   podman exec releasetracker /usr/local/bin/releasetracker healthcheck
   ```
3. Sign in via Web UI to rotate the admin password (or run offline `releasetracker reset-admin-password`).

## 3. 1.1.19 → Go Upgrade Handoff Procedure (Short Maintenance Window, Single Consumer)

### 3.1 Freeze & Preflight

1. **Freeze ingress**: Block non-admin write traffic and inbound webhook dispatch at the reverse proxy; pause manual deployments while preserving existing receipts, tasks, and notification outboxes.
2. **Drain in-flight tasks & readiness checks**: Wait for all `state = 'running'` deploy/recover tasks and active readiness observations to settle; record baseline counts of `queued`, `retry_wait`, `awaiting_approval`, and `needs_attention`.
   - Postpone cutover immediately if any `running` mutation (`mutation_started = true`) cannot drain or remote mutation state is uncertain.
3. **Database integrity audit**:
   ```bash
   releasetracker audit-database
   ```
   - Must exit `0` (zero FK violations). If legacy orphans exist, repair offline via `prune-orphans --dry-run` → `--confirm-stopped` and re-audit until exit `0`.

### 3.2 Single-Owner Handoff

4. **Stop legacy 1.1.19 consumer**: Stop the Python process/pod completely (on K3s scale to `replicas=0` and wait for pod termination) and confirm `SELECT COUNT(*) FROM tasks WHERE state='running' AND owner IS NOT NULL` equals `0`.
5. **Create & verify paired backup**:
   ```bash
   releasetracker pre-migration-backup
   releasetracker inspect-backup /app/backend/data/backups/<latest>.zip
   ```
6. **Migrate & Go read-only preflight**:
   - Run `migrate` (executes `recover-online-restore` → `pre-migration-backup` → `dbmate up`; index migration `20261020000001_task_and_admission_indexes.sql` is standalone and reversible).
   - Verify sessions, trackers, current selection snapshots, templates, decrypted credentials, release history, awaiting-approval tasks, and public task field filtering.
7. **Open Go runtime & observe**: Start the Go server, verify `/api/health/ready == 200` and zero duplicate remote writes. Live smoke tests must use dedicated isolated targets (e.g., nginx/haproxy fixtures), never production workloads.

## 4. Alerts & Stop-the-Line Criteria

| Signal / Metric | Stop-the-Line Threshold | Immediate Action |
|---|---|---|
| Unauthorized write / duplicate deploy | Any single unapproved or duplicated remote mutation | **STOP**: halt Go workers and external writes; enter Path B reconciliation |
| Unreadable keys / snapshots | `undecryptable_count > 0` or key/ciphertext error on startup | **STOP**: never regenerate keys; verify paired `system-secrets.json` SHA-256 |
| FK / relational integrity error | Non-zero `audit-database` or runtime FK constraint error | **STOP**: freeze writes; capture data-free audit counts and error buckets |
| Selection drift vs baseline | Deployed target version/digest diverges from 1.1.19 baseline | **STOP**: pause automatic updates and inspect selection diagnostics |
| Queue stalls / lock contention | Surge in `needs_attention` / `worker_interrupted`, SQLite lock wait > 1s, or `/metrics` 503 | Pause schedulers; check for stray consumer processes or storage contention |
| Duplicate notifications | Repeated delivery of the same event to a channel | Pause outbox delivery and inspect outbox leases |

## 5. Dual-Path Rollback SOP

### 5.1 Path A: Binary Rollback (No External Writes & Backward-Compatible Schema)

**Required preconditions (all must hold)**:
- Zero external deploy/recover mutations occurred after Go started (`remote_writes == 0`);
- No backward-incompatible state or ciphertext format was persisted.

**Verified Schema Guard**:
- Python 1.1.19 `SQLiteStorage.initialize()` strictly validates that `schema_migrations` matches its 26 canonical versions. If the optional reversible index migration `20261020000001_task_and_admission_indexes.sql` was applied, 1.1.19 fails closed with `RuntimeError: Database schema is not at the current canonical version`.

**Steps**:
1. Gracefully stop Go (`SIGTERM`, confirm exit code `0`).
2. If `20261020000001` was applied, run its `-- migrate:down` (`dbmate down`) to drop only the two indexes and remove `20261020000001` from `schema_migrations` (zero table/row data touched).
3. Start the pinned 1.1.19 Python image (`serve`) against the same `/app/backend/data` volume.
4. Verify `/api/health/ready == 200`, trackers/templates/tasks readable, and `undecryptable_count == 0`.

### 5.2 Path B: Freeze, Reconcile & Offline Paired Restore (External Writes Occurred or Compatibility Uncertain)

> **Critical invariant**: Restoring the SQLite database **does not** roll back already-mutated remote Kubernetes, Helm, Portainer, Docker, Podman, or SSH workloads, and historical tasks must **never** be replayed to fake recovery.

**Steps**:
1. **Freeze both runtimes**: Stop all Go and Python consumers completely.
2. **Offline paired restore**:
   ```bash
   releasetracker restore-backup /path/to/pre-cutover-archive.zip \
     --destination /app/backend/data \
     --confirm-stopped
   ```
   - Automatically sets `restore.review_required`, cancels all non-terminal queued/awaiting-approval deploy tasks (`state = 'cancelled'`, `approval_pending = 0`), and revokes pending notification intents so **stale authority can never revive**.
3. **Reconcile remote targets manually**: Audit every potentially affected remote workload (K8s image & `pullPolicy`, Helm revision, Portainer stack service config & container IDs, Docker/Podman containers, SSH Compose files) against desired state.
4. **Unlock only fresh changes**:
   ```bash
   releasetracker acknowledge-restore --confirm-reviewed
   ```
   - Confirm old pre-cutover approval tasks remain `cancelled` and only newly approved changes execute.

## 6. Measured Timings & Maintenance Window Estimate

Measured in isolated drills (`backend-go/compat/cutover_drill.sh` and `backend-go/bootstrap/cutover_drill_test.go`):

| Phase | Isolated Drill Measurement | Recommended Production Budget |
|---|---|---|
| `audit-database` + paired backup + `inspect-backup` | ~38 ms (small DB) | 1–3 min |
| Drain in-flight deploy / readiness checks | 0–30 s (drill) | 3–10 min (size to slowest rollout) |
| Index migration + Go startup ready | < 1 s (small DB) | 1–2 min |
| Path A compatible rollback (index down + 1.1.19 ready) | ~6.9 s | 2–5 min |
| Path B offline paired restore (`restore-backup`) | ~19–145 ms (small DB) | 5–15 min + manual remote reconciliation |
| **Recommended maintenance window** | — | **15–30 minutes** |
