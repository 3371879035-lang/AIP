const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

test('long conversations keep the composer and stop control visible', async t => {
  const browser = await chromium.launch({ headless: true, channel: process.env.AIP_TEST_BROWSER_CHANNEL || undefined });
  t.after(() => browser.close());
  const page = await browser.newPage();
  const dir = path.join(__dirname, 'dist');
  const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8')
    .replace(/<script[^>]*>[\s\S]*?<\/script>/g, '')
    .replace(/<link[^>]*>/g, '');
  await page.setContent(html);
  await page.addStyleTag({ path: path.join(dir, 'app.css') });
  await page.locator('#transcript').evaluate(node => {
    node.replaceChildren(...Array.from({ length: 120 }, (_, index) => {
      const message = document.createElement('div');
      message.className = 'message';
      message.textContent = `Step ${index}: ${'long-output-'.repeat(30)}`;
      return message;
    }));
  });
  await page.locator('#stopButton').evaluate(node => node.classList.remove('hidden'));
  await page.locator('#summaryText').evaluate(node => {
    node.textContent = '任务已暂停。当前结果与已确认的目标不一致，需要先澄清预期结果。';
  });
  await page.locator('#nextText').evaluate(node => {
    node.textContent = `请说明预期结果与现有输出的区别：${'unbroken-reference-'.repeat(30)}`;
  });
  await page.locator('#verificationLimits').evaluate(node => {
    node.parentElement.classList.remove('hidden');
    const item = document.createElement('li');
    item.textContent = `A required check has no independent evidence: ${'long-path-'.repeat(40)}`;
    node.appendChild(item);
  });
  await page.locator('#runActions').evaluate(node => {
    const action = document.createElement('button');
    action.textContent = 'Apply candidate'; action.className = 'primary-command'; node.appendChild(action);
  });
  for (const viewport of [{ width: 1368, height: 824 }, { width: 900, height: 700 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    for (const decision of [false, true]) {
      await page.locator('#decisionPanel').evaluate((node, visible) => node.classList.toggle('hidden', !visible), decision);
      const bounds = await page.locator('#stopButton').boundingBox();
      assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= viewport.height, `stop control outside viewport: ${JSON.stringify({ viewport, decision, bounds })}`);
      const transcript = await page.locator('#transcript').evaluate(node => ({ height: node.clientHeight, scroll: node.scrollHeight }));
      assert.ok(transcript.height > 0 && transcript.scroll > transcript.height, 'conversation must scroll inside its own region');
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, 'page must not overflow horizontally');
      assert.equal(await page.locator('#runActions button').isVisible(), true, 'candidate delivery action must remain available');
      for (const id of ['summaryText', 'nextText']) {
        assert.equal(await page.locator(`#${id}`).isVisible(), true, `${id} must remain available`);
        assert.equal(await page.locator(`#${id}`).evaluate(node => node.scrollWidth <= node.clientWidth), true, `${id} must wrap without horizontal overflow`);
        await page.locator(`#${id}`).scrollIntoViewIfNeeded();
        const textBounds = await page.locator(`#${id}`).boundingBox();
        const inspectorBounds = await page.locator('.inspector').boundingBox();
        assert.ok(textBounds.y < viewport.height && textBounds.y + textBounds.height > inspectorBounds.y, `${id} must be reachable inside the inspector`);
      }
      await page.locator('#overviewPanel').evaluate(node=>node.classList.add('hidden'));
      await page.locator('#detailsPanel').evaluate(node=>node.classList.remove('hidden'));
      assert.equal(await page.locator('#verificationLimits').isVisible(),true,'verification limits must remain available in technical details');
      assert.equal(await page.locator('#verificationLimits').evaluate(node=>node.scrollWidth<=node.clientWidth),true,'verification limits must wrap without horizontal overflow');
      await page.locator('#detailsPanel').evaluate(node=>node.classList.add('hidden'));
      await page.locator('#overviewPanel').evaluate(node=>node.classList.remove('hidden'));
    }
    if (process.env.AIP_LAYOUT_SCREENSHOTS) {
      fs.mkdirSync(process.env.AIP_LAYOUT_SCREENSHOTS, { recursive: true });
      await page.screenshot({ path: path.join(process.env.AIP_LAYOUT_SCREENSHOTS, `${viewport.width}.png`) });
    }
  }
});

test('the final AIP conclusion remains distinct from the visible work explanation', async t => {
  const browser = await chromium.launch({headless:true,channel:process.env.AIP_TEST_BROWSER_CHANNEL || undefined});
  t.after(()=>browser.close());
  const page = await browser.newPage(), dir = path.join(__dirname,'dist');
  const saved = process.env.AIP_PRESENTATION_RECEIPT ? JSON.parse(fs.readFileSync(process.env.AIP_PRESENTATION_RECEIPT,'utf8')) : null;
  const receipt = saved?.application_receipt || {
    run_id:'layout-run',run_status:'completed',verification:'partially_verified',delivery:'candidate',
    view:{summary:'已有结果，部分事项尚未验证。',required_next:'使用结果前，请查看尚未验证的事项。',
      limits:['Network behavior: unavailable'],report:'ALL PASS. 全程未联网，任务达成。\n'+ 'Changed config/app.json. '.repeat(90)},
  };
  const html = fs.readFileSync(path.join(dir,'index.html'),'utf8')
    .replace(/<script[^>]*>[\s\S]*?<\/script>/g,'').replace(/<link[^>]*>/g,'')
    .replace(/<meta[^>]*http-equiv="Content-Security-Policy"[^>]*>/g,'');
  await page.setContent(html);
  await page.addStyleTag({path:path.join(dir,'app.css')});
  await page.addScriptTag({path:path.join(dir,'app.js')});
  await page.evaluate(receipt=>{
    state.sessions=[{session_id:'layout',conversation_id:'layout',run_id:receipt.run_id,title:'验收结果',workspace:''}];
    state.activeId='layout';
    acceptReceipt(receipt);
    renderHistory([]);
  },receipt);
  for (const viewport of [{width:1368,height:824},{width:900,height:700},{width:390,height:844}]) {
    await page.setViewportSize(viewport);
    for (const theme of ['light','dark']) {
      await page.evaluate(theme=>document.documentElement.dataset.theme=theme,theme);
      const report = page.locator('.model-report');
      assert.equal(await report.isVisible(),true,'work explanation must be visible without an extra click');
      assert.equal(await page.locator('#verificationState').textContent(),'部分验证');
      const visible = await page.locator('.work-report').innerText();
      assert.ok(visible.includes(receipt.view.summary));
      for (const limit of receipt.view.limits) assert.ok(!visible.includes(limit));
      assert.equal(await page.locator('.work-conclusion').textContent(),[receipt.view.summary,receipt.view.required_next].filter(Boolean).join('\n'));
      assert.equal(await report.textContent(),receipt.view.report,'work explanation must not be filtered or translated');
      if (process.env.AIP_LAYOUT_SCREENSHOTS) {
        fs.mkdirSync(process.env.AIP_LAYOUT_SCREENSHOTS,{recursive:true});
        await page.screenshot({path:path.join(process.env.AIP_LAYOUT_SCREENSHOTS,`report-${viewport.width}-${theme}.png`)});
      }
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=window.innerWidth),true);
      assert.equal(await report.evaluate(node=>node.scrollWidth<=node.clientWidth),true,'work explanation must wrap');
    }
  }
});
