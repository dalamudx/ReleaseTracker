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
    page.on('response', r => { const pathname = new URL(r.url()).pathname; if (pathname.startsWith('/api/')) console.error(r.status(), pathname); });
    const me = await ctx.request.get(origin + '/api/auth/me');
    assert.equal(me.status(), 200, 'fixture cookie must authenticate through Go');
    page.setDefaultTimeout(8000);
    await page.goto(origin + '/executors');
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
  } catch (error) {
    console.error((await page?.locator('body').innerText())?.slice(-2500));
    throw error;
  } finally { await browser.close(); }
})().catch(error => { console.error(error.message); process.exitCode = 1; });
