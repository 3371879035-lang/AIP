# AIP V1 Alpha.3 Checker Fail-Closed Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prevent a Fresh-Context Checker requirement from passing when no Checker implementation is available, then publish a verified Alpha.3 build.

**Architecture:** `GraphRunner` remains the workflow authority, Harness remains the technical-fact authority, and assurance policy continues to permit an explicit mechanical Checker skip for A0 and fully mechanical A1 work. Only the invalid `fresh-context + nil Checker` branch changes: it becomes a structured, evidence-preserving hard stop.

**Tech Stack:** Go 1.26.5, Reasonix/AIP GraphRunner and runtime activities, Wails 2.12.0, pnpm 11.19.0, Windows amd64.

---

### Task 1: Add the regression test

**Files:**
- Modify: `internal/aip/runtime/checker_activity_test.go`

- [ ] Add `TestCheckerActivityFreshContextWithoutCheckerFailsClosed`.
- [ ] Assert `Passed=false`, `HardStop=true`, `needs_human_review`, and `fresh-context-checker-unavailable`.
- [ ] Assert the review node is blocked, the attempt is retained, and no technical pass or Checker verdict is fabricated.
- [ ] Run the test before implementation and confirm it fails.

### Task 2: Implement fail-closed behavior

**Files:**
- Modify: `internal/aip/runtime/checker_activity.go`

- [ ] Replace the nil Checker success branch with the existing structured hard-stop pattern.
- [ ] Preserve public attempt evidence and avoid retries, model calls, or new Builder attempts.
- [ ] Run the Checker Activity and Checker policy tests.

### Task 3: Run regression and architecture checks

- [ ] Run AIP, whole-repository, vet, Desktop, frontend, Reasonix Lab, and `git diff --check` verification.
- [ ] Record production-code delta, new runtime types/nodes/states, default model-call impact, state-authority impact, and removed/replaced paths.
- [ ] Confirm no unrelated tracked or untracked files changed.

### Task 4: Build and document Alpha.3

**Files:**
- Modify: `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md`

- [ ] Build `AIP.exe`, `cli/aip.exe`, the portable ZIP, and `build-manifest.json` in `D:\AI编程项目\AIP-builds\AIP-v1.0.0-alpha.3-20260827`.
- [ ] Verify CLI help, mechanical smoke, isolated Desktop startup, ZIP membership, and SHA-256 values.
- [ ] Record the source revision, exact verification evidence, build hashes, and the V2-only architecture debt.
- [ ] Preserve the pre-fix real HCI result as historical evidence without relabeling it as an Alpha.3 paid run.

### Experiment-driven V1 repair rule

Future V1 changes require reproducible evidence of an AIP routing, projection, authority, state, recovery, verification, or delivery defect. Each repair starts with a failing regression, prefers an existing module, removes or disables superseded production logic, and reruns the affected scenario plus full free regression. Model capability limits, unavailable external prerequisites, and unsuccessful research hypotheses remain evidence for honest delivery rather than reasons to add AIP scaffolding.
