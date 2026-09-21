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
  for (const viewport of [{ width: 1368, height: 824 }, { width: 900, height: 700 }, { width: 390, height: 844 }]) {
    await page.setViewportSize(viewport);
    for (const decision of [false, true]) {
      await page.locator('#decisionPanel').evaluate((node, visible) => node.classList.toggle('hidden', !visible), decision);
      const bounds = await page.locator('#stopButton').boundingBox();
      assert.ok(bounds.y >= 0 && bounds.y + bounds.height <= viewport.height, `stop control outside viewport: ${JSON.stringify({ viewport, decision, bounds })}`);
      const transcript = await page.locator('#transcript').evaluate(node => ({ height: node.clientHeight, scroll: node.scrollHeight }));
      assert.ok(transcript.height > 0 && transcript.scroll > transcript.height, 'conversation must scroll inside its own region');
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), true, 'page must not overflow horizontally');
    }
    if (process.env.AIP_LAYOUT_SCREENSHOTS) {
      fs.mkdirSync(process.env.AIP_LAYOUT_SCREENSHOTS, { recursive: true });
      await page.screenshot({ path: path.join(process.env.AIP_LAYOUT_SCREENSHOTS, `${viewport.width}.png`) });
    }
  }
});
