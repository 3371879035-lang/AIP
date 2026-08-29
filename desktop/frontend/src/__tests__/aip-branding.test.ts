import assert from "node:assert/strict";
import test from "node:test";

import { productSurfaceText } from "../lib/i18n";
import { en } from "../locales/en";
import { zh } from "../locales/zh";
import { zhTW } from "../locales/zh-TW";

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
