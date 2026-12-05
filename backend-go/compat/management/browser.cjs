// Drive the shipped SPA with a disposable Go HTTP server and synthetic cookies.
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const assert = require('node:assert/strict');
const { chromium } = require(require.resolve('playwright', {paths: [path.resolve('frontend')]}));

(async () => {
  const [origin, dir, csrf] = process.argv.slice(2);
  const browser = await chromium.launch();
  let page;
  try {
    const ctx = await browser.newContext({locale:'en-US',viewport:{width:1440,height:1000},serviceWorkers:'block'});
    await ctx.addInitScript(() => localStorage.setItem('language','en'));
    const cookies = [['access',fs.readFileSync(path.join(dir,'access'),'utf8')],['refresh','synthetic-ui-refresh'],['csrf',csrf]];
    await ctx.addCookies(cookies.map(([key,value]) => ({name:'releasetracker-'+key,value,url:origin,httpOnly:key!=='csrf'})));
    await ctx.route('**/*', r => new URL(r.request().url()).origin===origin ? r.continue() : r.abort());
    page = await ctx.newPage();
    page.setDefaultTimeout(6000);
    const wait = (method,url) => page.waitForResponse(r => r.request().method()===method && new URL(r.url()).pathname===url);
    const row = name => page.locator('tr').filter({has:page.getByText(name,{exact:true})});
    const action = async (name,item) => {
      await row(name).getByRole('button',{name:'Actions'}).click();
      await page.getByRole('menuitem',{name:item}).click();
    };
    await page.goto(origin+'/trackers');
    await page.getByRole('button',{name:'Add Tracker'}).click();
    let box=page.getByRole('dialog');
    await box.getByPlaceholder('e.g. release-tracker').fill('ui-created');
    await box.getByPlaceholder('owner/repo').fill('fixture/demo');
    let resp=wait('POST','/api/trackers');
    await box.getByRole('button',{name:'Save',exact:true}).click();
    assert.equal((await resp).status(),200);
    await row('ui-created').waitFor();
    await action('removal','Delete');
    resp=wait('DELETE','/api/trackers/removal');
    await page.getByRole('alertdialog').getByRole('button',{name:'Confirm'}).click();
    const conflict=await resp;
    assert.equal(conflict.status(),409);
    assert.equal((await conflict.json()).executors[0].name,'bound-to-nginx');
    await row('removal').waitFor();
    await action('removal','Edit');
    box=page.getByRole('dialog');
    await box.getByText('Image Name',{exact:true}).first().waitFor();
    await box.getByRole('button',{name:/stable/i}).first().click();
    await box.getByPlaceholder('Leave empty to include all versions').first().fill('^2\\.');
    resp=wait('PUT','/api/trackers/removal');
    await box.getByRole('button',{name:'Save',exact:true}).click();
    assert.equal((await resp).status(),200);
    resp=wait('POST','/api/trackers/removal/check');
    await row('removal').getByRole('button',{name:'Check',exact:true}).click();
    assert.equal((await resp).status(),202);
    await row('removal').click();
    resp=wait('GET','/api/trackers/removal/releases/history');
    await page.reload();
    await row('removal').click();
    const hist=await resp;
    assert.equal(hist.status(),200);
    assert((await hist.json()).items.some(r=>r.tag_name==='2.0' && r.digest==='sha256:'+'a'.repeat(64)));
    await page.locator('#tracker-detail-pane').getByText('2.0',{exact:true}).first().waitFor();
  } catch(e) {
    if(page) console.error(new URL(page.url()).pathname,(await page.locator('body').innerText()).slice(0,1600));
    if(page) console.error(await page.getByRole('dialog').locator('input,button').evaluateAll(es=>es.map(e=>e.getAttribute('placeholder')||e.innerText).filter(Boolean).slice(0,55)));
    throw e;
  } finally { await browser.close(); }
})().catch(e => {console.error(e.message);process.exitCode=1});
