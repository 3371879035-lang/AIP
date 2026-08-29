import assert from "node:assert/strict";
import test from "node:test";

import { productSurfaceText } from "../lib/i18n";
import { en } from "../locales/en";
import { zh } from "../locales/zh";
import { zhTW } from "../locales/zh-TW";
import { aipCopy } from "../components/AIPCopy";

import fs from "node:fs";
import path from "node:path";

test("AIP projects inherited metadata without a product-mode fallback", () => {
  assert.equal(productSurfaceText("Send a message to Reasonix"), "Send a message to AIP");
  assert.equal(productSurfaceText("Run reasonix doctor repair"), "Run aip doctor repair");
  assert.equal(productSurfaceText("Project hooks live in .reasonix/settings.json"), "Project hooks live in .aip/settings.json");
  assert.equal(productSurfaceText("MIT license"), "MIT license");
});

test("localized UI copy is natively AIP branded", () => {
  for (const [locale, dictionary] of Object.entries({ en, zh, "zh-TW": zhTW })) {
    for (const value of Object.values(dictionary)) {
      assert.equal(
        value.includes("Reasonix"),
        false,
        `${locale} should not depend on runtime replacement for its product name`,
      );
    }
  }
});

test("AIP defines a product marker and cyan-black palette", () => {
  const mainSource = fs.readFileSync(path.resolve("src/main.tsx"), "utf8");
  const styles = fs.readFileSync(path.resolve("src/styles.css"), "utf8");
  assert.match(mainSource, /data-product["'],\s*["']aip/);
  assert.match(mainSource, /applyTheme\(["']dark["'],\s*["']carbon["']/);
  assert.match(styles, /:root\[data-theme-style=["']carbon["']\]/);
  assert.match(styles, /--accent:\s*#2dd4bf/i);
  assert.match(styles, /--stage:\s*#050505/i);
});

test("About AIP names the primary base and AIP's concrete responsibilities", () => {
  const enDistribution = aipCopy("en", "aboutDistribution");
  const zhDistribution = aipCopy("zh", "aboutDistribution");
  const zhTWDistribution = aipCopy("zh-TW", "aboutDistribution");

  assert.match(enDistribution, /DeepSeek-Reasonix/);
  assert.match(enDistribution, /primary engineering base/i);
  assert.match(enDistribution, /GitHub open-source agent ecosystem/i);
  assert.match(enDistribution, /not an official DeepSeek-Reasonix release/i);
  assert.match(zhDistribution, /DeepSeek-Reasonix/);
  assert.match(zhDistribution, /主要工程基座/);
  assert.match(zhDistribution, /GitHub 开源 Agent 生态/);
  assert.match(zhDistribution, /不是 DeepSeek-Reasonix 的官方版本/);
  assert.match(zhTWDistribution, /DeepSeek-Reasonix/);
  assert.match(zhTWDistribution, /主要工程基座/);
  assert.match(zhTWDistribution, /GitHub 開源 Agent 生態/);
  assert.match(zhTWDistribution, /不是 DeepSeek-Reasonix 的官方版本/);

  const featureCopy = [
    aipCopy("en", "aboutFeatures"),
    aipCopy("zh", "aboutFeatures"),
    aipCopy("zh-TW", "aboutFeatures"),
  ].join("\n");
  for (const responsibility of [
    /task understanding and confirmation/i,
    /execution admission and permission boundaries/i,
    /failure diagnosis/i,
    /factual verification/i,
    /evidence-led delivery/i,
    /任务理解确认/,
    /执行准入与权限边界/,
    /執行准入與權限邊界/,
  ]) {
    assert.match(featureCopy, responsibility);
  }

  assert.doesNotMatch(
    [enDistribution, zhDistribution, zhTWDistribution].join("\n"),
    /source code from unspecified agent projects|基于各种开源 Agent 代码|基於各種開源 Agent 程式碼/i,
  );
});
