# Acceptance Ownership Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use executing-plans to implement this plan task-by-task.

**Goal:** Make the existing AIP Acceptance owner require evidence for the confirmed contract, and make resumed verification evaluate a fresh findings batch without deleting audit history.

**Architecture:** This is a prerequisite of step 4 in the approved product-entry cutover audit, not a new execution path. Keep the existing Harness interface, authenticated Evidence, Outcome Governor and Host. A Harness reports observations; it cannot reduce the confirmed acceptance scope by omitting a condition or marking it optional.

**Tech Stack:** Go, current AIP state store and existing mock-worker E2E fixtures.

## Task 1: Reproduce Ownership Failures

Files: `internal/aip/outcome/acceptance_test.go`, `internal/aip/e2e/recovery_e2e_test.go`.

- [x] Add tests where an unrelated passing check, an omitted contract result, or an optional failed contract result cannot yield Verified. Include constraints and non-goals; no task/language classifier.
- [x] Add a real Host/Store continuation test: first verification fails, next verification passes, same Run/Attempt completes; immutable old failure remains in the store but not the current Acceptance inputs.
- [x] Run focused tests and record failing output before implementation: seven coverage subcases and the continuation case failed on the baseline.

Expected assertions:
```go
if acceptance.Strength() == outcome.Verified { t.Fatal("uncovered contract was verified") }
if continued.RunID != first.RunID || continued.AttemptID != first.AttemptID { t.Fatal("verification lost work identity") }
```

## Task 2: Correct the Existing Owners

Files: `internal/aip/outcome/acceptance.go`, `internal/aip/host/host.go`.

- [x] Build the required condition set from the immutable contract's observable results, constraints and non-goals. Match exact confirmed condition text, not keyword or semantic guesses. Findings about other checks may add required failures/limitations but cannot satisfy missing task outcomes.
- [x] Aggregate every finding for a condition conservatively: failure dominates unavailable, unavailable dominates pass. Ignore the reporter's optional flag for contract conditions. Missing conditions remain unavailable, permitting honest candidate delivery.
- [x] Reject duplicate Finding IDs in a single Acceptance evidence set. Preserve distinct checks for the same condition.
- [x] At the start of each verification, retain non-Harness evidence but evaluate only the new Harness batch. Never delete historical evidence or overwrite old Acceptance records.
- [x] Adapt fixtures that previously claimed full verification using unrelated condition names; do not relax behavioral expectations or make fixture findings blindly mirror arbitrary contracts.

## Task 3: Verification and Disclosure

- [x] Run `go test ./internal/aip/... ./cmd/aip -count=1 -timeout=3m` and focused repeated recovery tests.
- [x] Run root `go vet ./...`, `git diff --check`, and independent adversarial review of the changed ownership paths. The review's order-dependent aggregation finding was reproduced, corrected and re-reviewed.
- [x] Record production line delta, actual test results, remaining generic-Harness and product-entry gaps in `docs/aip/AIP_ACCEPTANCE_OWNERSHIP_STAGE_RESULT.zh-CN.md`. The full suite has five failing packages, including a reproduced stream-cancellation cleanup timeout. No release, installation or claim of complete fusion from this prerequisite.
