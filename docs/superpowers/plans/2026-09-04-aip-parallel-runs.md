# AIP Parallel Run Governance Implementation Plan

**Status:** In progress.

> **For agentic workers:** Execute this plan sequentially. Do not add a global
> execution queue, workspace-name exception, provider-specific lock, or second
> Run state machine to make a concurrency fixture pass.

**Goal:** Make independent AIP Runs genuinely concurrent while serializing
state-changing operations for one Run and preserving candidate isolation when
multiple Runs start from the same source workspace.

**Architecture:** `TurnHost` remains the sole Run sequencer. A small internal
concurrency coordinator protects only injected ID/clock sources and one Run's
critical lifecycle at a time. It does not schedule work, persist state, own a
second status, or serialize different Run IDs. CandidateFactory and State keep
their existing per-Run filesystem layout and authenticated compare-before-
publish behavior.

**Tech Stack:** Go 1.26, `sync.Mutex`, existing AIP Host, State, Work,
Candidate, Engine, Authority, Harness, Acceptance, Delivery, and Presentation.

---

## Owner Transfer

```text
replaces:
  callers implicitly deciding whether TurnHost may be invoked concurrently
  unguarded duplicate continuation/recovery transitions for one Run

new owner:
  AIP TurnHost owns per-Run operation serialization

retained implementation:
  synchronous HandleTurn API
  per-Attempt Candidate snapshots
  authenticated State publication
  provider, Session, Agent Loop, tools, and Harness execution

exit proof:
  two independent Runs enter execution concurrently
  two Runs from one source write only distinct Candidate workspaces
  simultaneous continuation of one blocked Run creates at most one successor
  no global execution lock or provider-specific policy exists
```

## Frozen Scope

- No Desktop/CLI/ACP wiring, job queue, worker pool, background daemon, or UI.
- No cross-process distributed lease; persisted compare-before-publish remains
  the final integrity guard between processes.
- No shared-source writes. Every Run continues to write only its Candidate.
- No provider-specific concurrency wrapper or global model-call lock.
- No new Run status, Attempt status, Authority object, or persistence format.
- No Terminal, Git, MCP/plugin, sandbox, artifact-format, or language changes.

## Task 1: Establish failing concurrency proofs

**Files:**
- Create: `internal/aip/e2e/parallel_runs_e2e_test.go`

- [ ] Prove two independent Runs must both enter Engine execution before either
  is released; a global Host lock must deadlock/fail this test.
- [ ] Start both Runs from the same source workspace and prove their writes and
  final candidates are distinct while the source remains unchanged.
- [ ] Race two continuations of one blocked Run and prove only one successor
  Attempt reaches the Engine.
- [ ] Use deliberately non-thread-safe deterministic ID/clock test doubles so
  Host, not every product shell, owns safe access to those dependencies.

## Task 2: Implement the minimum AIP concurrency owner

**Files:**
- Modify: `internal/aip/host/host.go`
- Create: `internal/aip/host/concurrency.go`

- [ ] Add reference-counted per-Run operation locks with no global Run lock.
- [ ] Acquire the Run lock for new Run publication/execution after allocating
  its identity, for continuation before loading state, and for each recovery
  transition before reloading current state.
- [ ] Serialize calls to injected ID and Clock sources without holding that
  small resource lock during model, tool, filesystem, or Harness work.
- [ ] Preserve current typed state ownership and public API.

## Task 3: Verify and record the transfer

**Files:**
- Create: `docs/aip/AIP_PARALLEL_RUN_GOVERNANCE_STAGE_RESULT.zh-CN.md`
- Modify: `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`

- [ ] Run Host/E2E tests repeatedly and with the Go race detector when the
  current Windows toolchain supports it.
- [ ] Run `go test ./internal/aip/... -count=3`, `go vet ./...`, full repository
  tests, and `git diff --check`.
- [ ] Record production/test delta, default model-call delta, old
  responsibility removed, and the remaining product-shell limitation.

## Completion Rule

This stage completes only when independent Run execution overlaps in a real
Engine E2E test, same-source Candidates remain isolated, and one Run cannot
create duplicate continuation Attempts in one process. It does not claim that
the currently installed Desktop can run multiple conversations until the
Desktop product entry is migrated to this TurnHost.
