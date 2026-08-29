# AIP V1 Final Closure Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Produce a release-quality AIP V1 with one product entry, one parent execution path, a clean public CLI, real acceptance evidence, and matching release identities.

**Architecture:** Route every AIP CLI controller through one product-aware boot boundary and make the native worker require the existing parent `RuntimePort`. Move evaluator dispatch and fixtures to a development-only command without changing GraphRunner, Harness, or task contracts.

**Tech Stack:** Go 1.26.5, Wails Desktop, React/TypeScript frontend, PowerShell release tooling, Git.

---

### Task 1: AIP CLI Composition Ownership

**Files:**
- Modify: `internal/cli/cli.go`
- Modify: `internal/cli/tui_diagnostics_test.go`
- Test: `internal/cli/aip_product_runtime_test.go`

- [ ] Write a failing test proving that AIP product builds set
  `ForceNativeAIP=true` while the upstream product build remains false.
- [ ] Run the focused test and confirm the current generic build fails it.
- [ ] Add one `buildProductController` boundary used by both normal and quiet
  CLI profile setup; derive product identity once and call `boot.Build` with
  the corresponding option.
- [ ] Run CLI and AIP TurnHost tests and commit the isolated change.

### Task 2: Remove Independent Builder Fallback

**Files:**
- Modify: `internal/aip/adapter/reasonix.go`
- Modify: `internal/aip/adapter/reasonix_test.go`
- Modify: `internal/aip/native/coordinator_test.go`

- [ ] Write a failing test proving `ReasonixWorker.Execute` rejects a missing
  parent runtime before constructing a controller or making a model call.
- [ ] Run the focused test and observe the legacy Builder fallback.
- [ ] Remove the fallback branch and return a typed assembly error when
  `RuntimePort` is absent.
- [ ] Verify the parent execution path still uses one session and commit.

### Task 3: Separate Development Evaluators

**Files:**
- Modify: `internal/aipcli/aipcli.go`
- Modify: `internal/aipcli/aipcli_test.go`
- Create: `cmd/aip-smoke/main.go`
- Create: `internal/aipsmokecli/aipsmokecli.go`
- Move: `internal/aipcli/smoke.go`
- Move: `internal/aipcli/behavior_smoke.go`
- Move: `internal/aipcli/semantic_smoke.go`
- Move: `internal/aipcli/corpus_smoke.go`
- Move their focused tests to `internal/aipsmokecli/`.

- [ ] Write a failing public-help test rejecting `smoke`, `semantic-smoke`, and
  `corpus-smoke` from the user command surface.
- [ ] Move evaluator parsing and execution without changing fixture behavior.
- [ ] Verify `go list -deps ./cmd/aip` contains no AIP fixture packages.
- [ ] Verify `aip-smoke` retains deterministic diagnostics and commit.

### Task 4: Free Regression Gate

**Files:**
- Modify only files required by reproducible failures.

- [ ] Run focused AIP, CLI, GraphRunner, Harness, and Checker tests.
- [ ] Run `go test ./... -p 2 -count=1 -timeout 20m` and `go vet ./...`.
- [ ] Run Desktop Go tests, frontend `pnpm test:all`, and frontend build.
- [ ] Run repository Node checks, PowerShell tests, encoding checks, and
  `git diff --check`.
- [ ] Classify every failure as AIP, model, environment, evidence, or research;
  repair only reproducible AIP defects with a failing regression first.

### Task 5: Real-Model Acceptance Gate

**Files:**
- Write receipts outside the repository under
  `D:\AI编程项目\AIP-experiments\aip-v1-final-20260829`.
- Update: `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md`

- [ ] Run isolated chat and explore trials and confirm no execution state or
  workspace writes are created.
- [ ] Run simple execute and complex corrected-understanding trials.
- [ ] Run repeated-failure and missing-prerequisite trials.
- [ ] Record calls, cost, state, attempts, Harness evidence, and attribution
  without storing credentials or environment values.

### Task 6: Reproducible Release

**Files:**
- Modify: `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md`
- Modify: release manifest inputs and scripts only when verification exposes a
  deterministic mismatch.

- [ ] Build Desktop, CLI, portable archive, manifest, and SHA-256 listing from
  a clean tracked revision.
- [ ] Verify isolated install, new-terminal `aip help`, Desktop launch, and
  matching source/version identities.
- [ ] Replace the daily AIP installation only after candidate verification.
- [ ] Commit the final evidence, push the branch, and create the immutable V1
  release tag while retaining earlier rollback tags.

