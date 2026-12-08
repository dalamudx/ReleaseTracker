'use strict';
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const { chromium } = require(require.resolve('playwright', { paths: [path.resolve('frontend')] }));

(async () => {
  const [origin, root] = process.argv.slice(2);
  const browser = await chromium.launch();
  let page;
  try {
    const ctx = await browser.newContext({ locale: 'en-US', viewport: { width: 1440, height: 1000 }, serviceWorkers: 'block' });
    await ctx.addInitScript(() => localStorage.setItem('language', 'en'));
    const refresh = 'synthetic-ui-refresh';
    const csrf = 'ui.' + require('node:crypto').createHmac('sha256', refresh).update('ui').digest('hex');
    const cookies = [['access', fs.readFileSync(path.join(root, 'access'), 'utf8')], ['refresh', refresh], ['csrf', csrf]];
    await ctx.addCookies(cookies.map(([key, value]) => ({ name: 'releasetracker-' + key, value, url: origin, httpOnly: key !== 'csrf' })));
    await ctx.route('**/*', r => new URL(r.request().url()).origin === origin ? r.continue() : r.abort());
    page = await ctx.newPage();
    page.on('pageerror', error => console.error('SPA:', error.message));
    page.on('response', r => { const pathname = new URL(r.url()).pathname; if (pathname.startsWith('/api/')) console.error(r.status(), pathname); });
    const me = await ctx.request.get(origin + '/api/auth/me');
    assert.equal(me.status(), 200, 'fixture cookie must authenticate through Go');
    page.setDefaultTimeout(8000);
    const scenario = process.argv[4];
    if (scenario === 'approve' || scenario === 'reject') {
      const planPath = '/api/tasks/100/deployment-plan';
      const stored = page.waitForResponse(r => new URL(r.url()).pathname === planPath);
      await page.goto(origin + '/tasks?task=100');
      assert.equal((await stored).status(), 200);
      await page.getByRole('button', {name: 'Refresh plan', exact: true}).waitFor();
      const [review] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname === planPath && new URL(r.url()).searchParams.get('refresh') === 'true'),
        page.getByRole('button', {name: 'Refresh plan', exact: true}).click(),
      ]);
      assert.equal(review.status(), 200);
      const plan = await review.json();
      const approve = scenario === 'approve';
      const [result] = await Promise.all([
        page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/tasks/100/' + (approve ? 'approve' : 'cancel')),
        page.getByRole('button', {name: approve ? 'Approve and continue' : 'Cancel', exact: true}).click(),
      ]);
      assert.equal(result.status(), approve ? 202 : 200);
      if (approve) assert.deepEqual(result.request().postDataJSON(), {plan_id: plan.id, fingerprint: plan.fingerprint, plan_reviewed: true});
      return;
    }
    if (process.argv[4] === 'tasks') {
      for (const [id, action, label, code] of [[1, 'cancel', 'Cancel', 200], [10, 'retry', 'Retry fetch', 202]]) {
        const url = '/api/tasks/' + id;
        const detail = page.waitForResponse(r => new URL(r.url()).pathname === url);
        await page.goto(origin + '/tasks?task=' + id);
        assert.equal((await detail).status(), 200);
        const response = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === url + '/' + action);
        await page.getByRole('button', { name: label, exact: true }).click();
        assert.equal((await response).status(), code);
      }
      return;
    }
    await page.goto(origin + '/executors');
    const podman = scenario === 'podman-review';
    if (scenario === 'snapshots' || scenario === 'docker-review' || podman) {
      const executor = podman ? 'fixture-podman' : 'fixture-1';
      const api = '/api/executors/' + (podman ? 4 : 1);
      const row = page.locator('tr').filter({has: page.getByText(executor, {exact: true})}).first();
      await row.getByRole('button', {name: 'View execution history', exact: true}).click();
      const prefix = api + '/snapshots';
      const [list] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname === prefix),
        page.getByRole('tab', {name: 'Snapshots', exact: true}).click(),
      ]);
      const {items} = await list.json();
      if (scenario === 'docker-review' || podman) {
        const expected = JSON.parse(fs.readFileSync(path.join(root, podman ? 'review.json' : 'docker-review.json'), 'utf8'));
        const pos = items.findIndex(s => s.id === expected.id);
        assert.notEqual(pos, -1);
        const [response] = await Promise.all([
          page.waitForResponse(r => new URL(r.url()).pathname === api + '/rollback/preview'),
          page.getByTestId('executor-snapshot-item').nth(pos).getByTestId('executor-snapshot-rollback').click(),
        ]);
        const preview = await response.json();
        assert.equal(preview.snapshot_valid, true, preview.validation_error);
        // Go masks hostnames as well as other non-image configuration. The MAC covers the originals.
        assert.equal(preview.configuration_diff.review_fingerprint, expected.diff.review_fingerprint);
        const hostnames = expected.diff.lines.filter(l => l.path === '/create_config/hostname');
        if (!podman) assert.equal(hostnames.length, 2);
        for (const line of hostnames) {
          assert.match(line.value, /^"[a-f0-9]{12}"$/);
          Object.assign(line, {redacted: true, value: '***REDACTED***'});
        }
        if (!podman) {
          // Keep the private addresses masked in the Go preview; check the released evidence independently.
          const ips = expected.diff.lines.filter(l => l.path === '/networks/endpoints/fixture-aux/ipv4_address');
          assert.deepEqual(ips.map(l => [l.operation, l.value]), [['-', '"192.0.2.11"'], ['+', '"192.0.2.10"']]);
          for (const line of ips) Object.assign(line, {redacted: true, value: '***REDACTED***'});
        }
        if (podman) {
          for (const [key, before, after] of [['cpu_quota','70000','45000'], ['nano_cpus','700000000','450000000']]) {
            const cpu = expected.diff.lines.filter(l => l.path === '/create_config/' + key);
            assert.deepEqual(cpu.map(l => [l.operation, l.value]), [['-', before], ['+', after]]);
            for (const line of cpu) Object.assign(line, {redacted: true, value: '***REDACTED***'});
          }
          const limits = expected.diff.lines.filter(l => l.path === '/create_config/mem_limit');
          assert.deepEqual(limits.map(l => [l.operation, l.value]), [['-', '100663296'], ['+', '83886080']]);
          for (const line of limits) Object.assign(line, {redacted: true, value: '***REDACTED***'});
        }
        assert.deepEqual(preview.configuration_diff, expected.diff);
        const dialog = page.getByRole('alertdialog');
        await dialog.getByTestId('recovery-configuration-diff').waitFor();
        assert.ok(!(await dialog.innerText()).includes('private-'));
        await dialog.getByRole('textbox').fill(executor);
        assert.ok(await dialog.getByTestId('executor-rollback-confirm').isEnabled());
        const [submitted] = await Promise.all([
          page.waitForResponse(r => new URL(r.url()).pathname === api + '/rollback' && r.request().method() === 'POST'),
          dialog.getByTestId('executor-rollback-confirm').click(),
        ]);
        assert.equal(submitted.status(), 202, await submitted.text());
        return;
      }
      const item = page.getByTestId('executor-snapshot-item').first();
      const id = items[0].id;
      for (const action of ['lock', 'unlock']) {
        const [change] = await Promise.all([
          page.waitForResponse(r => new URL(r.url()).pathname === `${prefix}/${id}/${action}` && r.request().method() === 'POST'),
          item.getByTestId('executor-snapshot-' + action).click(),
        ]);
        assert.equal(change.status(), 200);
        assert.equal((await change.json()).locked, action === 'lock');
      }
      await item.getByTestId('executor-snapshot-lock').waitFor();
      const original = JSON.parse(fs.readFileSync(path.join(root, 'invalid-engine-preview.json'), 'utf8'));
      const pos = items.findIndex(snapshot => snapshot.id === original.snapshot_id);
      assert.notEqual(pos, -1);
      const [preview] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname === '/api/executors/1/rollback/preview'),
        page.getByTestId('executor-snapshot-item').nth(pos).getByTestId('executor-snapshot-rollback').click(),
      ]);
      assert.deepEqual(await preview.json(), original);
      const dialog = page.getByRole('alertdialog');
      await dialog.getByRole('alert').filter({hasText: original.validation_error}).waitFor();
      await dialog.getByRole('textbox').fill('fixture-1');
      assert.ok(await dialog.getByTestId('executor-rollback-confirm').isDisabled());
      return;
    }
    if (scenario === 'manual') {
      const [original] = JSON.parse(fs.readFileSync(path.join(root, 'manual-windows.json'), 'utf8'));
      const row = page.locator('tr').filter({has: page.getByText(original.config.name, {exact: true})});
      for (let click = 0; click < 2; click++) {
        const [run] = await Promise.all([
          page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/executors/1/run'),
          row.getByRole('button', {name: 'Run Now', exact: true}).click(),
        ]);
        assert.equal(run.status(), 202);
        assert.equal((await run.json()).task_id, original.task);
      }
      return;
    }
    const row = page.locator('tr').filter({ has: page.getByText('history-1', { exact: true }) });
    await row.waitFor();
    const [config] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === '/api/executors/1/config'),
      row.getByRole('button', { name: 'Edit', exact: true }).click(),
    ]);
    assert.equal(config.status(), 200);
    const body = await config.json();
    assert.equal(body.current_image, 'nginx:ui-fixture');
    assert.deepEqual(body.current_images, { container: 'nginx:ui-fixture' });
    await page.getByRole('dialog').locator('input[value="history-1"]').waitFor();
    await page.keyboard.press('Escape');
    const historyPath = '/api/executors/1/history';
    const [history] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === historyPath),
      row.getByRole('button', {name: 'View execution history', exact: true}).click(),
    ]);
    assert.equal((await history.json()).total, 24);
    const search = page.getByPlaceholder('Search execution history by image or message');
    const [filtered] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === historyPath && new URL(r.url()).searchParams.get('search') === 'needle'),
      search.fill('needle'),
    ]);
    const historyCases = JSON.parse(fs.readFileSync(path.join(root, 'executor-history.json'), 'utf8'));
    const expected = historyCases.find(c => c.url === historyPath + '?search=needle' && c.auth);
    assert.equal((await filtered.json()).total, expected.body.total);
    await page.getByRole('button', {name: 'Clear records', exact: true}).click();
    const [cleared] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === historyPath && r.request().method() === 'DELETE'),
      page.getByRole('alertdialog').getByRole('button', {name: 'Clear records', exact: true}).click(),
    ]);
    assert.equal((await cleared.json()).deleted, 11);
  } catch (error) {
    console.error((await page?.locator('body').innerText())?.slice(-2500));
    throw error;
  } finally { await browser.close(); }
})().catch(error => { console.error(error.message); process.exitCode = 1; });
