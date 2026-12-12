#!/usr/bin/env bash
# End-to-end M4 5.12 verification: build linux/amd64 Go RC image, audit zero-Python runtime,
# mount a real 1.1.19 data volume, run migrate-and-serve, smoke-test the real frontend via Playwright,
# and verify graceful SIGTERM exit.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

legacy_image=$(jq -er .image compat/baseline/release.json)
work=$(mktemp -d /data/temp/pi-task.XXXXXX)
export TMPDIR=$work TMP=$work TEMP=$work
p=(podman --root "$work/graph" --runroot "$work/run" --tmpdir "$work/libpod" --events-backend none)
rc_image="localhost/releasetracker-go:rc-smoke"

cleanup() {
    "${p[@]}" rm -f -t 1 rc-smoke legacy-seed >/dev/null 2>&1 || true
    "${p[@]}" rmi -f "$rc_image" >/dev/null 2>&1 || true
    if findmnt -rn -o TARGET | grep -F "$work/" >/dev/null; then
        echo "Mounted leftover under $work" >&2
        return 1
    fi
    rm -rf -- "$work" && test ! -e "$work"
}
trap 'rc=$?; cleanup || exit 1; exit "$rc"' EXIT
trap 'exit 130' INT TERM

echo "==> [1/6] Building linux/amd64 Go release-candidate image from Dockerfile..."
"${p[@]}" build --retry=5 --retry-delay=3s --format docker --platform linux/amd64 -f Dockerfile -t "$rc_image" .

echo "==> [2/6] Auditing image metadata, zero Python dependencies, CA/tzdata/dbmate/helm/static..."
arch=$("${p[@]}" image inspect --format '{{.Os}}/{{.Architecture}}' "$rc_image")
test "$arch" = "linux/amd64" || { echo "unexpected arch: $arch" >&2; exit 1; }
hc=$("${p[@]}" image inspect --format '{{json .HealthCheck.Test}}' "$rc_image")
img_bytes=$("${p[@]}" image inspect --format '{{.Size}}' "$rc_image")
echo "Image arch=$arch size_bytes=$img_bytes healthcheck=$hc"
echo "$hc" | grep -Fq "/usr/local/bin/releasetracker" && echo "$hc" | grep -Fq "healthcheck"
echo "$hc" | grep -Fqi "python" && { echo "HEALTHCHECK still references python!" >&2; exit 1; } || true

"${p[@]}" run --rm --entrypoint /bin/sh "$rc_image" -eu -c '
    # Zero Python dependencies check
    for bin in python python3 pip pip3 uv; do
        if command -v "$bin" >/dev/null 2>&1; then
            echo "UNEXPECTED PYTHON BINARY: $bin" >&2; exit 1
        fi
    done
    if find / -xdev \( -name "libpython*.so*" -o -name "*.pyc" \) 2>/dev/null | grep -q .; then
        echo "UNEXPECTED PYTHON ARTIFACTS FOUND" >&2; exit 1
    fi
    # Required tools, CA certs, timezone data, static frontend, migrations
    dbmate --version
    helm version --short
    test -s /etc/ssl/certs/ca-certificates.crt
    test -f /usr/share/zoneinfo/Asia/Shanghai
    tz_code=$(TZ=Asia/Shanghai date +%Z)
    test "$tz_code" = "CST" || { echo "unexpected TZ code: $tz_code" >&2; exit 1; }
    test -s /app/backend/static/index.html
    ls /app/backend/static/assets/*.js >/dev/null
    test -f /app/backend/dbmate/migrations/20261020000001_task_and_admission_indexes.sql
    test -f /app/backend/dbmate/migrations/20261021000001_task_run_now.sql
    # Subprocess template rendering (zero Python)
    rendered=$(/usr/local/bin/releasetracker render-template <<'JSON'
{"title":"Release {{ name }}","body":"Version {{ version }}","contexts":[{"name":"GoRC","version":"2.0.0"}]}
JSON
    )
    echo "render-template output: $rendered"
    echo "$rendered" | grep -Fq "Release GoRC" && echo "$rendered" | grep -Fq "Version 2.0.0"
'

echo "==> [3/6] Seeding real 1.1.19 legacy data volume (26 migrations + admin + credential + tracker + base_url)..."
"${p[@]}" pull --quiet "$legacy_image" >&2
mkdir -m 700 "$work/data"
cat > "$work/seed_1119.py" <<'PY'
import asyncio, json, subprocess
from datetime import datetime, timezone
from releasetracker.models import Credential
from releasetracker.paths import database_path, system_secrets_path
from releasetracker.services.auth import AuthService, pwd_context
from releasetracker.services.system_keys import SystemKeyManager
from releasetracker.storage.sqlite import SQLiteStorage

async def main():
    subprocess.run(["/app/backend/scripts/docker-entrypoint.sh", "migrate"], check=True)
    keys = SystemKeyManager(system_secrets_path())
    await keys.initialize()
    store = SQLiteStorage(str(database_path()), keys)
    try:
        await store.initialize()
        await store.set_setting("system.timezone", "Asia/Shanghai")
        await store.set_setting("system.base_url", "https://console.example/app")
        await store.set_setting("system.pre_migration_backup", "true")
        await store.create_credential(Credential(name="legacy-gh-cred", type="github", token="ghp_legacy_smoke_token_12345"))
        svc = AuthService(store, keys)
        await svc.ensure_admin_user()
        admin = await store.get_user_by_username("admin")
        await store.update_user_password(admin.id, pwd_context.hash("SmokeAdmin!2026"))
        db = await store._get_connection()
        now_iso = datetime.now(timezone.utc).replace(microsecond=0).isoformat()
        await db.execute("INSERT INTO aggregate_trackers(id,name,enabled,description,changelog_policy,release_notes_config,created_at,updated_at) VALUES(1,'smoke-nginx',1,'Legacy 1.1.19 tracker','primary','{}',?,?)", (now_iso, now_iso))
        ch_json = json.dumps([{"name": "stable", "type": "stable", "enabled": True}])
        src_cfg = json.dumps({"image": "nginx", "release_channels": [{"release_channel_key": "stable", "name": "stable", "type": "stable", "enabled": True}]})
        await db.execute("INSERT INTO trackers(name,type,enabled,channels,interval,version_sort_mode,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES('smoke-nginx','container',1,?,60,'semver',50,30,1,'releases',?,?)", (ch_json, now_iso, now_iso))
        await db.execute("INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,enabled,source_config,source_rank,created_at,updated_at) VALUES(10,1,'docker','container',1,?,0,?,?)", (src_cfg, now_iso, now_iso))
        await db.commit()
    finally:
        await store.close()

asyncio.run(main())
PY
"${p[@]}" run --rm --name legacy-seed --pull=never --network=none --no-healthcheck \
    -v "$work/data:/app/backend/data:Z" \
    -v "$work/seed_1119.py:/seed_1119.py:ro" \
    "$legacy_image" python /seed_1119.py

echo "==> [4/6] Mounting 1.1.19 data volume into Go RC image and running migrate-and-serve..."
port=$(node -e 'const n=require("net");const s=n.createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close();});')
"${p[@]}" run -d --name rc-smoke \
    -e TZ=Asia/Shanghai \
    -p "127.0.0.1:${port}:8000" \
    -v "$work/data:/app/backend/data:Z" \
    "$rc_image" migrate-and-serve >/dev/null

# Wait for non-Python healthcheck inside the container to pass
ready=0
for _ in $(seq 1 60); do
    if "${p[@]}" exec rc-smoke /usr/local/bin/releasetracker healthcheck >/dev/null 2>&1; then
        ready=1; break
    fi
    sleep 0.25
done
if [ "$ready" -ne 1 ]; then
    echo "RC container failed healthcheck! Logs:" >&2
    "${p[@]}" logs rc-smoke >&2
    exit 1
fi
echo "Container non-Python healthcheck passed on port $port"

# Verify Go migrations and the paired pre-migration backup.
mig_count=$(sqlite3 "$work/data/releases.db" "SELECT COUNT(*) FROM schema_migrations")
has_idx=$(sqlite3 "$work/data/releases.db" "SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_tasks_kind_executor_id','idx_deployment_admission_events_unexpanded')")
run_now_cols=$(sqlite3 "$work/data/releases.db" "SELECT COUNT(*) FROM pragma_table_info('tasks') WHERE name IN ('run_now_requested_at','run_now_requested_by')")
backup_zips=$(ls "$work/data/backups/"*.zip 2>/dev/null | wc -l)
echo "Post-migration state: migrations=$mig_count new_indexes=$has_idx pre_migration_backups=$backup_zips"
test "$mig_count" -eq 28
test "$run_now_cols" -eq 2
test "$has_idx" -eq 2
test "$backup_zips" -ge 1

echo "==> [5/6] Running real frontend Playwright smoke test against Go RC container..."
cat > "$work/smoke_ui.cjs" <<'JS'
'use strict';
const assert = require('node:assert/strict');
const path = require('node:path');
const { chromium } = require(require.resolve('playwright', { paths: [path.resolve('frontend')] }));

const base = process.argv[2];

async function main() {
  // Step A: Verify configured base_url injects <base href="/app/"> + unique CSP nonce + no-store + JSON 404
  const r1 = await fetch(base + '/trackers');
  assert.equal(r1.status, 200);
  const html1 = await r1.text();
  assert.ok(html1.includes('<base href="/app/">'), 'missing <base href="/app/">');
  assert.equal(r1.headers.get('cache-control'), 'no-store');
  assert.equal(r1.headers.get('x-content-type-options'), 'nosniff');
  const nonces1 = [...html1.matchAll(/<script nonce="([^"]+)"/g)].map(m => m[1]);
  assert.ok(nonces1.length >= 1, 'expected CSP script nonce');
  assert.ok((r1.headers.get('content-security-policy') || '').includes(`'nonce-${nonces1[0]}'`));

  const r2 = await fetch(base + '/');
  const html2 = await r2.text();
  const nonces2 = [...html2.matchAll(/<script nonce="([^"]+)"/g)].map(m => m[1]);
  assert.notEqual(nonces1[0], nonces2[0], 'CSP nonce must rotate per request');

  const r404 = await fetch(base + '/api/does-not-exist');
  assert.equal(r404.status, 404);
  assert.deepEqual(await r404.json(), { detail: 'Not found' });

  // Login via API to verify legacy 1.1.19 admin + encrypted credential + clear base_url for root browser smoke
  const loginRes = await fetch(base + '/api/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'admin', password: 'SmokeAdmin!2026' }),
  });
  assert.equal(loginRes.status, 200, 'legacy 1.1.19 admin login failed');
  const loginJson = await loginRes.json();
  const token = loginJson.access_token || (loginJson.token && loginJson.token.access_token);
  assert.ok(token, 'missing access_token');

  // Verify encrypted 1.1.19 credential decrypts cleanly
  const credRes = await fetch(base + '/api/credentials', { headers: { Authorization: `Bearer ${token}` } });
  assert.equal(credRes.status, 200);
  const creds = await credRes.json();
  const credList = Array.isArray(creds) ? creds : (creds.items || []);
  assert.ok(credList.some(c => c.name === 'legacy-gh-cred'), 'missing legacy 1.1.19 credential');

  // Clear system.base_url so direct http://127.0.0.1:<port>/ browser navigation resolves /assets/* at root
  const delBase = await fetch(base + '/api/settings/system.base_url', {
    method: 'DELETE',
    headers: { Authorization: `Bearer ${token}` },
  });
  assert.equal(delBase.status, 200);
  const rootHtml = await (await fetch(base + '/')).text();
  assert.ok(rootHtml.includes('<base href="/">'), 'base_url hot update to / failed');

  // Step B: Full headless Chromium smoke using the real built frontend
  const browser = await chromium.launch({ headless: true });
  const pageErrors = [];
  const httpErrors = [];
  try {
    const context = await browser.newContext();
    const page = await context.newPage();
    await page.route(/https?:\/\/fonts\.(googleapis|gstatic)\.com\/.*/, r => r.fulfill({ status: 200, contentType: 'text/css', body: '' }));
    page.on('pageerror', err => pageErrors.push(String(err)));
    page.on('console', msg => {
      if (msg.type() === 'error') pageErrors.push(`console.error: ${msg.text()}`);
    });
    page.on('response', resp => {
      if (resp.status() >= 400) httpErrors.push(`${resp.status()} ${resp.url()}`);
    });

    await page.goto(base + '/login', { waitUntil: 'networkidle' });
    await page.locator('input[name="username"], input[autocomplete="username"], input[type="text"]').first().fill('admin');
    await page.locator('input[type="password"]').first().fill('SmokeAdmin!2026');
    await page.locator('button[type="submit"]').first().click();
    await page.waitForURL(u => !u.pathname.endsWith('/login'), { timeout: 15000 });
    await page.waitForLoadState('networkidle');

    // Visit all primary SPA pages and verify legacy 1.1.19 data renders cleanly with zero errors
    await page.goto(base + '/trackers', { waitUntil: 'networkidle' });
    await page.getByText('smoke-nginx').first().waitFor({ timeout: 10000 });

    for (const route of ['/executors', '/tasks', '/history', '/runtime-connections', '/credentials', '/webhooks', '/settings']) {
      await page.goto(base + route, { waitUntil: 'networkidle' });
      const bodyText = await page.locator('body').innerText();
      assert.ok(bodyText.trim().length > 20, `empty render on ${route}`);
    }

    assert.deepEqual(pageErrors, [], `unexpected page/console errors: ${pageErrors.join("; ")}`);
    assert.deepEqual(httpErrors, [], `unexpected >=400 responses: ${httpErrors.join("; ")}`);
    console.log('Playwright real-frontend smoke passed across all 8 SPA pages (including legacy 1.1.19 smoke-nginx), 0 page/console errors, 0 >=400 responses');
  } finally {
    await browser.close();
  }
}

main().catch(err => {
  console.error(err);
  process.exit(1);
});
JS
node "$work/smoke_ui.cjs" "http://127.0.0.1:${port}"

echo "==> [6/6] Verifying graceful SIGTERM shutdown (exit code 0)..."
"${p[@]}" stop -t 6 rc-smoke >/dev/null
exit_code=$("${p[@]}" inspect --format '{{.State.ExitCode}}' rc-smoke)
echo "SIGTERM exit code: $exit_code"
test "$exit_code" -eq 0
echo "ALL 5.12 RC IMAGE CHECKS PASSED"
