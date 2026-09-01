// Run: tsx src/__tests__/aip-workbench-overview.test.tsx

import { JSDOM } from "jsdom";
import React from "react";
import { act } from "react";
import { createRoot } from "react-dom/client";
import type { AIPWorkbenchView } from "../lib/types";

let failed = 0;
function ok(value: boolean, label: string) {
  if (value) process.stdout.write(`  PASS  ${label}\n`);
  else {
    process.stdout.write(`  FAIL  ${label}\n`);
    failed += 1;
  }
}

const dom = new JSDOM("<!doctype html><html><body><div id=\"root\"></div></body></html>", {
  pretendToBeVisual: true,
  url: "http://localhost/",
});
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.window = dom.window as unknown as Window & typeof globalThis;
globalThis.document = dom.window.document;
Object.defineProperty(globalThis, "navigator", { configurable: true, value: dom.window.navigator });
globalThis.Node = dom.window.Node;
globalThis.HTMLElement = dom.window.HTMLElement;
globalThis.Event = dom.window.Event;
globalThis.localStorage = dom.window.localStorage;

const [{ LocaleProvider, useI18n }, { AIPWorkbenchOverview }] = await Promise.all([
  import("../lib/i18n"),
  import("../components/AIPWorkbenchOverview"),
]);

const rootEl = document.getElementById("root");
if (!rootEl) throw new Error("missing root");
const root = createRoot(rootEl);

function OverviewHarness({ view }: { view: AIPWorkbenchView | null }) {
  const { locale } = useI18n();
  return <AIPWorkbenchOverview view={view} locale={locale} />;
}

const view: AIPWorkbenchView = {
  available: true,
  status: {
    runId: "run-42",
    runState: "completed",
    deliveryState: "delivered",
    verificationState: "verified",
    state: "worker-failed",
    attempt: 2,
    modelCalls: 4,
    maxCalls: 12,
    cost: { amount: 0.18, currency: "CNY" },
    costKnown: true,
  },
  understanding: {
    available: true,
    interpretation: "Build a local tool and verify its output.",
    goal: "Create the requested local tool.",
    confirmationRequired: true,
    confirmationStatus: "confirmed",
    questions: [],
  },
  task: {
    available: true,
    goal: "Create the requested local tool.",
    outcomes: ["A working command-line entry point"],
    nonGoals: ["No network access"],
  },
  boundary: {
    available: true,
    readRoots: 1,
    writeRoots: 1,
    createRoots: 1,
    permissions: ["Project files only"],
    riskBounds: ["No global install"],
  },
  acceptance: [{ id: "AC-1", description: "Output is created", expected: "A readable artifact" }],
  plan: { summary: "Inspect and implement the local path.", steps: ["Inspect project", "Implement tool"] },
  evidence: [
    { id: "command:test", category: "command", summary: "A controlled test command ran", status: "passed", exitCode: 0, output: "stdout: passed\nstderr: warning" },
    { id: "checker", category: "checker", summary: "pass", status: "passed" },
  ],
  delivery: {
    available: true,
    summary: "The requested tool was created and checked.",
    completed: ["A local command-line entry point"],
    partial: [],
    failed: [],
    unknown: [],
    risks: ["External files still need user review"],
    rollback: "Remove the new command file.",
    evidence: ["command:test", "checker"],
  },
};

await act(async () => {
  root.render(<LocaleProvider><OverviewHarness view={null} /></LocaleProvider>);
});
ok(rootEl.querySelector("[data-testid=aip-workbench-overview]") === null, "ordinary chat has no invented AIP overview");

await act(async () => {
  root.render(<LocaleProvider><OverviewHarness view={view} /></LocaleProvider>);
});
const text = rootEl.textContent || "";
ok(rootEl.querySelector("[data-testid=aip-workbench-overview]") !== null, "published AIP run renders in the existing overview");
ok(text.includes("Create the requested local tool.") && text.includes("A working command-line entry point"), "task and observable outcome are shown");
ok(text.includes("Confirmed") && text.includes("Verified"), "understanding confirmation and verification status are distinct");
ok(text.includes("AC-1") && text.includes("command:test") && text.includes("checker"), "acceptance and concrete evidence IDs are retained");
ok(rootEl.querySelector(".aip-workbench__technical-details:not([open])") !== null, "technical evidence is collapsed by default");
ok(rootEl.querySelector(".aip-workbench__output summary")?.textContent === "Redacted command output", "command output remains opt-in and labelled as redacted");
ok(!text.includes("GraphRunner") && !text.includes("private transcript"), "internal graph and private transcript labels are not rendered");

const contradictoryView: AIPWorkbenchView = {
  ...view,
  status: {
    ...view.status,
    runState: "blocked",
    deliveryState: "candidate",
    verificationState: "unverified",
    state: "ready verified passed",
    needsInput: true,
  },
};
await act(async () => {
  root.render(<LocaleProvider><OverviewHarness view={contradictoryView} /></LocaleProvider>);
});
const contradictoryText = rootEl.textContent || "";
ok(contradictoryText.includes("Waiting for you") && !contradictoryText.includes("Verified"), "explicit AIP axes override contradictory legacy worker status");

await act(async () => root.unmount());
dom.window.close();
if (failed > 0) process.exit(1);
