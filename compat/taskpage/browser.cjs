'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const { chromium } = require(require.resolve('playwright', { paths: [path.resolve('frontend')] }));

const [dir, side] = process.argv.slice(2);
const socketPath = path.join(dir, 'test.sock');
const queries = [
  '', '?include_total=true&limit=2', '?include_total=yes&offset=80',
  '?before=9&kind=fetch&search=preview&category=processing&include_total=1',
  '?state=awaiting_approval&include_total=on', '?category=failed', '?search=%25',
  '?kind=deploy&kind=fetch&offset=1&limit=2', '?limit=0_2.00&include_total=t',
  '?category=wrong&kind=any&limit=0&offset=-1&include_total=maybe',
  '?before=abc&search=' + '界'.repeat(201),
];
const contractHeaders = ['content-type', 'x-total-count', 'www-authenticate', 'set-cookie'];

async function main() {
  const server = http.createServer((req, res) => {
    const upstream = http.request({ socketPath, method: req.method, path: req.url, headers: req.headers }, r => {
      res.writeHead(r.statusCode, r.headers);
      r.pipe(res);
    });
    upstream.on('error', () => { res.writeHead(503); res.end(); });
    req.pipe(upstream);
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const origin = `http://127.0.0.1:${server.address().port}`;
  let browser;
  try {
    for (let i = 0; !(await fetch(origin + '/tasks')).ok; i++) {
      if (i >= 100) throw Error('fixture not ready');
      await new Promise(resolve => setTimeout(resolve, 125));
    }
    browser = await chromium.launch({ headless: true });
    const ctx = await browser.newContext({ serviceWorkers: 'block' });
    const { access } = JSON.parse(fs.readFileSync(path.join(dir, 'identity.json')));
    await ctx.addCookies([
      { name: 'releasetracker-access', value: access, httpOnly: true, url: origin },
      { name: 'releasetracker-csrf', value: 'synthetic-read-only', url: origin },
    ]);
    const effects = {};
    await ctx.route('**/*', route => {
      const req = route.request();
      const dest = new URL(req.url());
      if (dest.origin === origin && req.method() === 'GET') return route.continue();
      const action = req.method() + ' ' + (dest.origin === origin ? 'local' : dest.hostname) + dest.pathname;
      effects[action] = (effects[action] || 0) + 1;
      return route.abort();
    });
    const page = await ctx.newPage();
    const first = page.waitForResponse(r => r.url().includes('/api/tasks?') && r.url().includes('include_total=true'));
    await page.goto(origin + '/tasks');
    const result = await first;
    assert.equal(result.status(), 200);
    assert.ok(Array.isArray(await result.json()));
    assert.equal(await result.headerValue('x-total-count'), '13');
    const oldRow = page.getByTitle('Preview item 12', { exact: true }).first();
    await oldRow.waitFor();
    const filtered = page.waitForResponse(r => new URL(r.url()).searchParams.get('search') === 'Preview item 9');
    await page.getByRole('textbox').fill('Preview item 9');
    assert.equal(await (await filtered).headerValue('x-total-count'), '1');
    await oldRow.waitFor({ state: 'hidden' });
    await page.getByTitle('Preview item 9', { exact: true }).first().waitFor();

    const registryFailed = page.waitForResponse(r => new URL(r.url()).searchParams.get('search') === 'Preview item 11');
    await page.getByRole('textbox').fill('Preview item 11');
    const registryResponse = await registryFailed;
    assert.equal(registryResponse.status(), 200);
    const [failedTask] = await registryResponse.json();
    assert.equal(failedTask.state, 'failed');
    assert.equal(failedTask.error_code, 'registry_authentication_failed');
    await page.getByTitle('Preview item 11', { exact: true }).first().waitFor();
    assert.equal(new URL(page.url()).pathname, '/tasks');
    assert.equal((await ctx.request.get(origin + '/api/auth/me')).status(), 200);
    const responses = [];
    for (const query of queries) {
      const response = await ctx.request.get(origin + '/api/tasks' + query);
      const body = await response.json();
      const headers = Object.entries(response.headers()).filter(([key]) => contractHeaders.includes(key));
      responses.push({ status: response.status(), headers, body });
      assert.ok(!JSON.stringify(body).includes('private-fixture-marker'));
    }
    const dashboard = page.waitForResponse(r => new URL(r.url()).pathname === '/api/releases/latest');
    await page.goto(origin + '/');
    assert.equal((await dashboard).status(), 200);
    await page.getByText('isolated-pair', {exact:true}).first().waitFor();
    const latest = '/api/releases/latest';
    const pair = '/api/trackers/isolated-pair/current';
    const currentQueries = [pair, pair+'?channel=stable-right', '/api/trackers/current-oracle/current', '/api/trackers/synthetic/current', '/api/trackers/absent/current', pair+'?channel=absent', latest, latest+'?search=ISOLATED', latest+'?prerelease=yes', latest+'?limit=0', latest+'?prerelease=maybe&limit=foo', latest+'?include_history=false', latest+'?channel=stable-right', latest+'?tracker=absent', latest+'?tracker=isolated-pair&channel=absent', latest+'?tracker=isolated-pair&channel=stable-left', latest+'?tracker=isolated-pair&channel=stable-right'];
    currentQueries.push('/api/trackers/legacy-view/current', latest+'?tracker=legacy-view', latest+'?tracker=legacy-view&channel=archive-channel');
    let matrix;
    for(const p of currentQueries){
      const resp = await ctx.request.get(origin+p);
      const body = await resp.json();
      if(p===pair){assert.equal(resp.status(),200); matrix=body.matrix.rows[0]; assert.deepEqual(matrix.channel_keys,['stable-left','stable-right']);}
      if(p.endsWith('&channel=stable-right')){
        const s=matrix.source_contributions.find(c=>c.source_key===`image-${side==='left'?'left':'right'}`);
        assert.equal(body.length,1); assert.equal(body[0].digest,s.digest);assert.equal(body[0].identity_key,s.commit_sha);
        assert.deepEqual(body[0].primary_source,{source_release_history_id:s.source_release_history_id,source_key:s.source_key,source_type:s.source_type});
        // Compare the remaining fields byte-for-value. The divergent fields above are checked, not ignored.
        body[0].digest=body[0].identity_key='<asserted-source-identity>';body[0].primary_source='<asserted-source>';
      }
      const headers=Object.entries(resp.headers()).filter(([key])=>contractHeaders.includes(key));
      responses.push({status:resp.status(),headers,body});
    }
    if(side==='left') assert.equal(await (await ctx.request.get(origin+'/__test__/row-changes')).text(),'0');
    assert.deepEqual(Object.keys(effects),['GET fonts.googleapis.com/css2']);
    assert.ok([1,2].includes(effects['GET fonts.googleapis.com/css2']));
    fs.writeFileSync(path.join(dir, side + '.json'), JSON.stringify({ clock: '2000-01-01T00:00:00+00:00', responses, effects }));
    console.log(`${side}: shipped SPA displayed tasks and current releases; ${queries.length} task and ${currentQueries.length} current HTTP cases`);
  } finally {
    if (browser) await browser.close();
    server.closeAllConnections();
    await new Promise(resolve => server.close(resolve));
  }
}
main().catch(error => { console.error(error.message); process.exitCode = 1; });
