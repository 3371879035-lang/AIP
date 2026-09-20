# AIP Product Entry P2 Implementation Plan

> **Scope:** Complete the execution-to-usable-result loop without adding a
> sandbox, permission framework, language rule, product state machine, or
> whole-Controller adapter.

**Goal:** Let an AIP Run produce real candidate changes, dynamically verify a
sealed candidate in a disposable copy, preserve limited candidates when full
verification is unavailable, and apply an explicitly selected Delivery to the
source workspace with conflict detection, backups, and crash-recoverable item
records.

**Architecture:** AIP Work remains the only Run/Attempt authority, AIP
Authority remains the only product permission source, Outcome remains the only
Evidence/Acceptance/Delivery authority, and Presentation remains the only
user-facing projection. The Execution Engine keeps using the mature provider,
Agent Loop, file, terminal, plugin, and sandbox implementations as low-level
capabilities. `workspacelease` and filesystem snapshot mechanics are reused at
the apply boundary; the old Controller, old completion policy, and caller-owned
copy/apply logic are not imported.

**Non-goals:** P2 does not migrate the old CLI/TUI/Desktop/ACP entry points,
change the sandbox, add a runtime-specific verifier, introduce a second
permission system, automatically install dependencies, or treat a Worker exit
code/message as completion.

## Frozen Invariants

- A sealed candidate is immutable. Dynamic verification runs only in a
  disposable verification copy and cannot update the Candidate hash.
- Verification commands are selected from task, project, environment, and
  observed capability facts. No Python, Node, Go, framework, filename, or
  command is a product default.
- `Run`, `Verification`, and `Delivery` remain separate axes.
- A missing verifier or dependency does not erase the candidate and does not
  count as an implementation Attempt failure.
- Candidate execution is concurrent. Only application to the same canonical
  source workspace is serialized by `workspacelease`.
- Applying a Delivery requires an explicit AIP action and the existing AIP
  Authority. A Worker request cannot widen it.
- Every production abstraction added below must replace a named caller-owned
  responsibility. Wrapping the old Controller or old Delivery policy is a stop
  condition.

## Task 1: Freeze P1 And Add P2 Failing Contract Tests

**Files:**
- Modify: `docs/superpowers/plans/2026-09-08-aip-product-entry-p1.md`
- Create: `internal/aip/e2e/dynamic_verification_e2e_test.go`
- Create: `internal/aip/e2e/delivery_apply_e2e_test.go`
- Modify: `internal/aip/e2e/continuity_e2e_test.go`
- Modify: `cmd/aip/cli_e2e_test.go`

- [x] Commit the independently reviewed P1 stabilization before P2 production
  edits. Record its revision and the unchanged known Windows environment
  failures.
- [x] Add a failing E2E where the Worker writes runnable project output, the
  verifier executes a project-provided check in a disposable copy, and the
  sealed candidate hash remains unchanged.
- [x] Add language-neutral fixtures covering a shell-only file task, a project
  command exposed by the fixture, and an unavailable command. Assert no
  runtime-specific fallback is invented by AIP.
- [x] Add a failing E2E proving a verifier outage produces a candidate Delivery
  with explicit limits and leaves the Run state independent from Verification.
- [x] Add a failing E2E for explicit apply, baseline conflict, interrupted
  multi-file apply, and same-workspace concurrent apply.
- [x] Add a failing E2E proving a missing dependency resumes the same Run and
  same candidate lineage without incrementing implementation failure count.
- [x] Add a black-box `cmd/aip` test for `deliver`/`apply` status and restart
  recovery; do not call Host internals directly for the acceptance path.

**Red command:**

```powershell
& 'C:\Users\huani\.cache\aip-dev\go1.26.5\bin\go.exe' test ./internal/aip/e2e ./cmd/aip -run 'DynamicVerification|DeliveryApply|DependencyResume' -count=1
```

## Task 2: Create An Authenticated Disposable Verification Workspace

**Files:**
- Create: `internal/aip/outcome/verification_workspace.go`
- Create: `internal/aip/outcome/verification_workspace_test.go`
- Modify: `internal/aip/outcome/outcome.go`
- Modify: `internal/aip/app/compose.go`

- [x] Introduce one mechanical verification-workspace factory under Outcome.
  It copies only the authenticated sealed candidate into a Run/Attempt-scoped
  temporary root outside the candidate and source workspaces.
- [x] Bind creation to the current Run, succeeded Attempt, Candidate ID/hash,
  and Authority; reject links, overlapping roots, replacement, and stale seals.
- [x] Make cleanup explicit and idempotent. A restart may remove an abandoned
  verification copy but must never remove candidate or source data.
- [x] Keep this type free of model, command, Acceptance, Delivery, or product
  state decisions.
- [x] Reuse the secure direct-root traversal/copy behavior already proven by
  CandidateFactory. If reuse requires extracting a package-private filesystem
  helper, move the helper once; do not copy a second traversal implementation.

**Responsibility replaced:** caller-created verification directories and checks
that mutate or trust the sealed candidate.

## Task 3: Extend The Existing Inspection Harness With Dynamic Observation

**Files:**
- Modify: `internal/aip/outcome/inspection.go`
- Modify: `internal/aip/outcome/inspection_test.go`
- Modify: `internal/aip/app/compose.go`
- Modify: `internal/aip/e2e/dynamic_verification_e2e_test.go`

- [x] Keep the existing fresh-context InspectionHarness as the single default
  Harness. Add execution capability to that Harness instead of creating a
  parallel checker.
- [x] Give the verifier read access to the confirmed inputs and read/write plus
  process capability only inside the disposable verification copy. It must not
  receive source-workspace write access or Worker conversation/history.
- [x] Supply observed environment/tool availability as facts. Let the verifier
  inspect the project and choose an appropriate check; do not encode language
  examples or fallback chains in prompts or Go branches.
- [x] Record actual process boundary, command, exit, output, and file-change
  observations as Harness evidence. A reported historical test result remains
  static evidence, not dynamic proof.
- [x] If no suitable dynamic check exists, return `unavailable` for that
  condition while retaining any independent static findings. Do not fail the
  whole Harness merely because one execution capability is absent.
- [x] Revalidate the candidate seal before and after verification and prove the
  verification copy cannot alter it.

**Responsibility replaced:** caller-owned verification commands and exit-code
completion decisions. The existing static InspectionHarness remains the owner
and gains truthful dynamic observations.

## Task 4: Preserve Candidate Delivery Across Partial Verification

**Files:**
- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/outcome/acceptance.go`
- Modify: `internal/aip/outcome/delivery.go`
- Modify: `internal/aip/presentation/presentation.go`
- Modify: `internal/aip/e2e/independent_outcome_axes_e2e_test.go`
- Modify: `internal/aip/e2e/verification_outage_e2e_test.go`

- [x] Evaluate each confirmed acceptance condition from all current Harness
  findings without collapsing `fail` and `unavailable`.
- [x] Offer a candidate Delivery whenever an authenticated sealed candidate
  exists, including `partially_verified` and `unverified`, with exact limits.
- [x] Keep the Run lifecycle truthful: a failed required condition can block
  the Run; unavailable external verification can leave usable work as a
  limited candidate. No branch may convert Worker `done` or process exit zero
  into completion.
- [x] Present the useful result, evidence strength, and one actionable blocker
  in ordinary language. Keep command output and internal owner names in
  technical details.
- [x] Preserve retry-safe Outcome publication and verification-only resume on
  the same succeeded Attempt.

**Responsibility replaced:** callers that suppress candidate results until all
verification is available or merge Run/Verification/Delivery into ready/failed.

## Task 5: Add AIP-Owned Conflict-Safe Delivery Application

**Files:**
- Create: `internal/aip/outcome/apply.go`
- Create: `internal/aip/outcome/apply_test.go`
- Modify: `internal/aip/outcome/delivery.go`
- Modify: `internal/aip/outcome/ledger.go`
- Modify: `internal/aip/state/outcome.go`
- Modify: `internal/aip/state/outcome_test.go`
- Modify: `internal/aip/host/actions.go`
- Modify: `internal/aip/host/inspect.go`

- [x] Extend the existing authenticated Delivery record with destination and
  per-item application facts; do not create a second Delivery state machine.
- [x] Compute a deterministic change set from the candidate source baseline and
  sealed candidate. Include create, update, and delete operations without
  following links outside either root.
- [x] Before each item, compare the current source bytes with the original
  baseline. Apply only non-conflicting authorized changes.
- [x] Acquire the existing `workspacelease` lazily at application time, not
  during candidate execution or verification. Two Runs may execute in parallel;
  only same-workspace application is serialized.
- [x] Save overwritten/deleted original bytes under the AIP state root before
  replacement. Write staged files and publish with same-filesystem atomic
  rename where supported.
- [x] Persist an authenticated per-item journal before and after each mutation.
  Restart must distinguish pending, applied, and conflicted items. Publication
  failures must preserve the source in place instead of requiring a synthetic
  restored state.
- [x] On conflict, preserve source and candidate, report the exact paths, and do
  not mark Delivery `delivered`. Never run `git reset --hard` or replace the
  whole source directory.
- [x] Confirm `Delivered` only after every authorized item is durably applied.
  A partial or interrupted application remains the same Delivery with factual
  progress.

**Responsibility replaced:** caller copies of candidate trees, caller-owned
backup/overwrite behavior, and callers that mark delivered without a durable
source result.

## Task 6: Expose Delivery Actions Through The P1 Product Entry

**Files:**
- Modify: `cmd/aip/protocol.go`
- Modify: `cmd/aip/plugin.go`
- Modify: `cmd/aip/plugin_test.go`
- Modify: `cmd/aip/cli_e2e_test.go`
- Modify: `internal/aip/host/events.go`
- Modify: `internal/aip/host/events_test.go`

- [x] Add `apply_delivery` and `delivery_status` actions correlated to
  ConversationID, RunID, and DeliveryID. Reject cross-conversation, stale, and
  already superseded actions.
- [x] Publish waiting, applying, conflict, interrupted, and delivered events
  from authenticated AIP state. Do not mirror old Controller events.
- [x] Make repeated identical actions idempotent and modified replay explicit.
- [x] Ensure stop/cancel during application stops new file mutations, persists
  the uncertain/pending item, and allows explicit same-Delivery recovery.
- [x] Keep `candidate` inspection available regardless of full verification or
  application outcome.

**Responsibility replaced:** external scripts/UI code that copies candidate
files and infers Delivery from command success.

## Task 7: Resume Environmental Blockers In The Same Run

**Files:**
- Modify: `internal/aip/execution/fact.go`
- Modify: `internal/aip/execution/request.go`
- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/work/transitions.go`
- Modify: `internal/aip/state/store.go`
- Modify: `internal/aip/e2e/continuity_e2e_test.go`
- Modify: `internal/aip/e2e/repair_diagnosis_e2e_test.go`

- [x] Represent a capability/setup prerequisite as an execution fact distinct
  from implementation failure. Base classification on where the failure
  occurred and observed tool facts, not language/error-string keywords.
- [x] Block the Run while retaining the current candidate and Attempt lineage.
  Continuing after the environment changes must not silently create a new Run
  or consume an implementation-failure count.
- [x] Keep the existing two-failed-Attempt diagnosis trigger. The third write
  still requires isolated fact-only diagnosis; environmental blocking must not
  trigger it.
- [x] Preserve interruption/crash recovery and request idempotency while
  resuming the same Run.

**Responsibility replaced:** callers that translate any missing command or
non-zero exit into terminal Run failure or a new task.

## Task 8: Exit Old Caller-Owned P2 Paths And Audit Dependencies

**Files:**
- Modify only confirmed callers found by the audit under `internal/cli`,
  `internal/desktop`, or helper packages; P3 entry migration remains out of
  scope.
- Create: `docs/aip/AIP_PRODUCT_ENTRY_P2_STAGE_RESULT.zh-CN.md`

- [x] Search for candidate copy, verification command execution, exit-code
  ready/completed mapping, `ConfirmDelivery` calls, and source-file mutation
  outside AIP owners.
- [x] For every P2 responsibility now reachable from `cmd/aip`, remove or make
  unreachable the duplicate production branch in the same change. Do not
  delete low-level terminal/file/sandbox implementations still consumed by the
  AIP Execution Engine.
- [x] Add dependency tests proving `internal/aip` does not import the old
  Controller, recovery owner, old delivery policy, Desktop, or CLI product
  state.
- [x] Record the new production owner, exited old path, retained implementation,
  production add/delete counts, default model-call delta, and state-authority
  count.

## Task 9: P2 Verification Gate

- [x] Run focused tests at least three times for concurrency, crash recovery,
  verification isolation, approval correlation, and application conflicts.
- [x] Run `go test ./internal/permission ./internal/aip/... ./cmd/aip -count=1`.
- [x] Run full repository Go tests and preserve a machine-readable receipt.
- [x] Run `go vet ./...` and `git diff --check`.
- [x] Ask an independent reviewer to inspect candidate immutability, dynamic
  evidence truthfulness, write-lease scope, apply crash windows, backup and
  conflict behavior, state-axis separation, and absence of language rules.
- [x] Fix concrete findings through the owning module and rerun the relevant
  red-green tests.
- [x] Commit the verified P2 result. Do not install, push, or call P3-P5
  complete.

## P2 Completion Evidence

P2 is complete only when the real `aip` binary can demonstrate all of the
following from persisted state:

1. Candidate files are actually changed by the Execution Engine.
2. A project-appropriate check actually runs in a disposable verification
   copy, while the sealed candidate hash remains unchanged.
3. A limited candidate remains available when full verification cannot run.
4. An explicit delivery action applies non-conflicting authorized changes to
   the source with durable backups and item records.
5. Conflicts and interrupted applies preserve both source and candidate and can
   resume without duplicate mutation.
6. Missing dependencies resume in the same Run without being counted as an
   implementation failure.
7. Two implementation failures still trigger the existing fact-isolated
   diagnosis before a third write.
8. No caller, Worker message, process exit code, or old Controller branch can
   independently declare Run completion or Delivery.
