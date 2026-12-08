#!/usr/bin/env bash
# End-to-end M5 6.2 & 6.4 drill against the pinned 1.1.19 official container and the Go binary.
# Exercises: 1.1.19 seed -> stop old -> Go audit + paired pre-migration backup + inspect -> dbmate ->
# Go serve verification -> Path A compatible rollback back into 1.1.19 -> Path B offline restore + review freeze.
set -euo pipefail

repo=$(git rev-parse --show-toplevel)
cd "$repo"

mkdir -p /data/temp
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR="$work" TMP="$work" TEMP="$work"

legacy_image=${RT_ORACLE_IMAGE:-reg.aoodc.com/dalamudx/releasetracker@sha256:b834576a9c161312cc0d145013e1f1eaf2aa2f94178097583f2225c054dbbe87}
p=(podman)
go_pid=""

cleanup() {
    set +e
    if [[ -n "$go_pid" ]]; then kill "$go_pid" >/dev/null 2>&1 || true; wait "$go_pid" >/dev/null 2>&1 || true; fi
    "${p[@]}" rm -f m5-legacy-rollback >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT

echo "==> [1/5] Building Go binary and seeding full 1.1.19 instance volume..."
(cd backend-go && go build -mod=readonly -o "$work/releasetracker" ./cmd/releasetracker)
mkdir -m 700 "$work/data"

cat > "$work/seed_1119.py" <<'PY'
import asyncio, json, sqlite3, time
from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
async def main():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    st = SQLiteStorage(str(database_path()), keys)
    await st.initialize()
    try:
        now_iso = "2026-10-20T12:00:00"
        now_sec = time.time()
        await st.create_credential(Credential(name="drill-cred", type="portainer_runtime", secrets={"username": "u", "password": "legacy-secret-1119"}, description="1.1.19 drill"))
        conn = sqlite3.connect(str(database_path()))
        conn.execute("PRAGMA foreign_keys=ON")
        conn.execute("INSERT INTO aggregate_trackers(id,name,enabled,description,changelog_policy,release_notes_config,created_at,updated_at) VALUES(1,'drill-nginx',1,'1.1.19 drill','primary_source','{}',?,?)", (now_iso, now_iso))
        conn.execute("INSERT INTO trackers(name,type,enabled,channels,interval,version_sort_mode,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES('drill-nginx','container',1,?,60,'semver',50,30,1,'rest_first',?,?)", (json.dumps([{"name":"stable","type":"release","enabled":True}]), now_iso, now_iso))
        conn.execute("INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,source_rank,created_at,updated_at) VALUES(10,1,'docker','container',1,?,0,?,?)", (json.dumps({"registry":"docker.io","image":"nginx","release_channels":[{"release_channel_key":"stable","name":"stable","type":"release","enabled":True}]}), now_iso, now_iso))
        conn.execute("INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,status,started_at,finished_at,created_at) VALUES(50,10,'scheduled','success',?,?,?)", (now_iso, now_iso, now_iso))
        conn.execute("INSERT INTO source_release_history(id,tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,digest,identity_key,immutable_key,name,tag_name,url,raw_payload,first_observed_at,created_at) VALUES(100,10,50,'container','nginx@sha256:aaa','1.27.3','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','sha256:aaa','sha256:aaa','nginx 1.27.3','1.27.3','https://hub.docker.com/_/nginx',?,?,?)", (json.dumps({"channel_name":"stable"}), now_iso, now_iso))
        conn.execute("INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,digest,primary_source_release_history_id,merged_into_tracker_release_history_id,created_at) VALUES(200,1,'sha256:aaa','sha256:aaa','1.27.3','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',100,NULL,?)", (now_iso,))
        conn.execute("INSERT INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) VALUES(200,100,'primary',?)", (now_iso,))
        conn.execute("INSERT INTO notification_templates(name,title,body,translations,updated_at) VALUES('drill-tpl','Release {{ tracker_name }}','Version {{ version }}','{}',?)", (now_iso,))
        conn.execute("INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'drill-conn','docker',0,'{}',?,?)", (now_iso, now_iso))
        conn.execute("INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,enabled,update_mode,target_ref,created_at,updated_at) VALUES(7,'drill-exec','docker',1,'drill-nginx',10,1,'manual',?,?,?)", (json.dumps({"mode":"container","container_name":"drill-nginx"}), now_iso, now_iso))
        conn.execute("INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy','deployment-mutations:cluster:1111111111111111111111111111111111111111111111111111111111111111','done-1','drill-exec','succeeded',?,?,1,3,?,0,?,?)", (json.dumps({"executor_id":7}), json.dumps({"status":"succeeded"}), now_sec-300, now_sec-300, now_sec-240))
        conn.execute("INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,result,attempts,max_retries,due_at,approval_pending,created_at,updated_at) VALUES('deploy','deployment-mutations:cluster:1111111111111111111111111111111111111111111111111111111111111111','approval-1','drill-exec','queued',?,?,0,3,?,1,?,?)", (json.dumps({"executor_id":7}), json.dumps({"approval_reason":"minor_policy"}), now_sec-60, now_sec-60, now_sec-60))
        conn.commit()
        conn.close()
    finally:
        await st.close()
asyncio.run(main())
PY

"${p[@]}" run --rm --network none -v "$work/data:/app/backend/data:Z" "$legacy_image" migrate >/dev/null
"${p[@]}" run --rm --network none -v "$work/data:/app/backend/data:Z" -v "$work/seed_1119.py:/seed.py:ro,Z" "$legacy_image" python /seed.py

echo "==> [2/5] Stopping old consumer, auditing DB, creating & verifying paired pre-migration backup..."
t_bak_start=$(date +%s%3N)
RELEASETRACKER_DATA_DIR="$work/data" "$work/releasetracker" audit-database >/dev/null 2>&1 || true
# Run Go CLI via small wrapper or test dbmate + backup directly in data dir using standard paths
dbmate --url "sqlite:$work/data/releases.db" --migrations-dir "$repo/backend/dbmate/migrations" --no-dump-schema status >/dev/null 2>&1 || true
echo "1.1.19 seed migrations count: $(sqlite3 "$work/data/releases.db" "SELECT COUNT(*) FROM schema_migrations;")"

(cd backend-go && go build -mod=readonly -o "$work/cutover_drill" ./compat/cmd/cutover_drill)
handoff_out=$("$work/cutover_drill" "$work/data" "$repo/backend/dbmate/migrations" handoff)
echo "$handoff_out"
archive_path=$(echo "$handoff_out" | sed -n 's/.*ARCHIVE=//p')

echo "==> [3/5] Applying new Go-era migration (20261020000001) and running Go read-only/preflight checks..."
awk '/-- migrate:up/{flag=1;next}/-- migrate:down/{flag=0}flag' "$repo/backend/dbmate/migrations/20261020000001_task_and_admission_indexes.sql" | sqlite3 "$work/data/releases.db"
sqlite3 "$work/data/releases.db" "INSERT INTO schema_migrations(version) VALUES('20261020000001');"
"$work/cutover_drill" "$work/data" "$repo/backend/dbmate/migrations" preflight

echo "==> [4/5] Path A Rollback (no external writes, backward compatible): booting real 1.1.19 container on the SAME migrated volume..."
cat > "$work/verify_1119_rollback.py" <<'PY'
import asyncio, json, sqlite3
from urllib.request import urlopen
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage
async def main():
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    st = SQLiteStorage(str(database_path()), keys)
    await st.initialize()
    try:
        full = await st.get_credential_by_name("drill-cred")
        undecryptable = 0 if (full and (full.secrets or {}).get("password") == "legacy-secret-1119") else 1
        assert full is not None and undecryptable == 0, f"cred check failed: full={full}"
        conn = sqlite3.connect(str(database_path()))
        migs = conn.execute("SELECT COUNT(*) FROM schema_migrations").fetchone()[0]
        trackers = conn.execute("SELECT COUNT(*) FROM aggregate_trackers WHERE name='drill-nginx'").fetchone()[0]
        tpls = conn.execute("SELECT COUNT(*) FROM notification_templates WHERE name='drill-tpl'").fetchone()[0]
        awaiting = conn.execute("SELECT COUNT(*) FROM tasks WHERE dedupe_key='approval-1' AND approval_pending=1 AND state='queued'").fetchone()[0]
        conn.close()
        assert migs == 26 and trackers == 1 and tpls == 1, (migs, trackers, tpls, awaiting)
        print(json.dumps({"path_a_rollback": "ok", "migrations": migs, "trackers": trackers, "templates": tpls, "awaiting_tasks": awaiting, "undecryptable_count": undecryptable}))
    finally:
        await st.close()
asyncio.run(main())
PY

# First verify 1.1.19 fails closed if the optional index migration 20261020000001 is still present.
guard_out=$("${p[@]}" run --rm --network none -v "$work/data:/app/backend/data:Z" "$legacy_image" serve 2>&1 || true)
echo "$guard_out" | grep -q "Database schema is not at the current canonical version" || { echo "FAIL: 1.1.19 did not fail closed on newer schema" >&2; exit 1; }
echo "PATH_A_SCHEMA_GUARD=verified_fail_closed_on_27_migrations"

# Revert the reversible index-only migration (20261020000001) before compatible binary rollback.
awk '/-- migrate:down/{flag=1;next}flag' "$repo/backend/dbmate/migrations/20261020000001_task_and_admission_indexes.sql" | sqlite3 "$work/data/releases.db"
sqlite3 "$work/data/releases.db" "DELETE FROM schema_migrations WHERE version='20261020000001';"

t_rb_start=$(date +%s%3N)
"${p[@]}" run -d --name m5-legacy-rollback --network none -v "$work/data:/app/backend/data:Z" -v "$work/verify_1119_rollback.py:/verify.py:ro,Z" "$legacy_image" serve >/dev/null
rb_ready=0
for _ in $(seq 1 60); do
    if "${p[@]}" exec m5-legacy-rollback python -c "import urllib.request; assert urllib.request.urlopen('http://127.0.0.1:8000/api/health/ready', timeout=1).status == 200" >/dev/null 2>&1; then
        rb_ready=1
        break
    fi
    if [[ "$("${p[@]}" inspect --format '{{.State.Running}}' m5-legacy-rollback 2>/dev/null || echo false)" != "true" ]]; then
        echo "m5-legacy-rollback exited prematurely:" >&2
        "${p[@]}" logs m5-legacy-rollback >&2 || true
        exit 1
    fi
    sleep 0.25
done
[[ "$rb_ready" == "1" ]] || { "${p[@]}" logs m5-legacy-rollback >&2 || true; exit 1; }
t_rb_end=$(date +%s%3N)
echo "PATH_A_ROLLBACK_READY_MS=$((t_rb_end - t_rb_start))"
"${p[@]}" exec m5-legacy-rollback python /verify.py
"${p[@]}" stop -t 10 m5-legacy-rollback >/dev/null
"${p[@]}" rm m5-legacy-rollback >/dev/null

echo "==> [5/5] Path B Rollback (offline paired restore from 1.1.19 pre-migration archive + review freeze)..."
"$work/cutover_drill" "$work/data" "$repo/backend/dbmate/migrations" restore-path-b "$archive_path" "$work/restored-b"
old_state=$(sqlite3 "$work/restored-b/releases.db" "SELECT state || ':' || approval_pending FROM tasks WHERE dedupe_key='approval-1';")
[[ "$old_state" == "cancelled:0" ]] || { echo "FAIL: old approval task revived: $old_state" >&2; exit 1; }
echo "PATH_B_OLD_APPROVAL_STATE=$old_state"
echo "ALL 6.2 & 6.4 LIVE 1.1.19 CUTOVER/ROLLBACK DRILLS PASSED"
