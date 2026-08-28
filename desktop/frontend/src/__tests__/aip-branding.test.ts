import assert from "node:assert/strict";
import test from "node:test";

import { productSurfaceText } from "../lib/i18n";
import { en } from "../locales/en";
import { zh } from "../locales/zh";
import { zhTW } from "../locales/zh-TW";

import fs from "node:fs";
import path from "node:path";

test("competition builds replace only user-facing upstream product copy", () => {
  assert.equal(productSurfaceText("Send a message to Reasonix", true), "Send a message to AIP");
  assert.equal(productSurfaceText("MIT license", true), "MIT license");
  assert.equal(productSurfaceText("Reasonix", false), "Reasonix");
});

test("competition builds hide the upstream product name in localized UI copy", () => {
  for (const [locale, dictionary] of Object.entries({ en, zh, "zh-TW": zhTW })) {
    for (const value of Object.values(dictionary)) {
      assert.equal(
        productSurfaceText(value, true).includes("Reasonix"),
        false,
        `${locale} should not expose the upstream product name`,
      );
    }
  }
});

test("competition builds define an AIP product marker and cyan-black palette", () => {
  const mainSource = fs.readFileSync(path.resolve("src/main.tsx"), "utf8");
  const styles = fs.readFileSync(path.resolve("src/styles.css"), "utf8");
  assert.match(mainSource, /data-product["'],\s*["']aip/);
  assert.match(mainSource, /applyTheme\(["']dark["'],\s*["']carbon["']/);
  assert.match(styles, /:root\[data-theme-style=["']carbon["']\]/);
  assert.match(styles, /--accent:\s*#2dd4bf/i);
  assert.match(styles, /--stage:\s*#050505/i);
});
