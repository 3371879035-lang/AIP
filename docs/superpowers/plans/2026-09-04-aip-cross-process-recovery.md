# AIP Cross-Process Recovery Implementation Plan

## Goal

Make the existing AIP-owned Run chain survive a process restart without adding a second lifecycle, recovery controller, permission system, or automatic execution path.

After an unexpected shutdown, an authoritative `running` Run must become `blocked`, its current Attempt must become `interrupted`, and only an explicit user continuation may create the next Attempt in the same Run and reuse the preserved Candidate.

## Frozen Ownership

- `work.Governor` remains the only authority for Run and Attempt transitions.
- `state.Store` only persists and restores authenticated owner records. It does not decide task meaning or execute work.
- `host.TurnHost` coordinates recovery as an explicit AIP action. Recovery never invokes the execution engine.
- `CandidateFactory` preserves and continues the existing isolated Candidate.
- Interrupted work is not an implementation failure and must not contribute to repeated-failure diagnosis.
- Existing Reasonix recovery, controller, transcript, permission, and sandbox paths are not imported.

## Threat Boundary

Persisted record-owner material provides continuity and detects accidental corruption, mixed roots, and records signed by another AIP state identity. Files are created atomically inside the protected AIP state root with restrictive permissions.

It does not claim to defend against a malicious process running as the same operating-system account with permission to replace the entire AIP state root. This stage will not add DPAPI, a keychain, a new database, or another security framework.

## Tasks

1. Add failing tests proving that independent process compositions currently cannot restore the same Work, Authority, and Outcome records.
2. Add one strict persisted owner-material format and three fixed owner domains: `work`, `authority`, and `outcome`.
3. Make `state.Store` atomically load or create those identities and reject unknown domains, malformed material, links, and conflicting identities.
4. Allow the three existing Governors to be constructed from their corresponding restored Owner. Keep `NewGovernor` for isolated tests only.
5. Make production composition load the three persisted identities from the configured state root before constructing AIP modules.
6. Add `AttemptInterrupted` and the existing Governor transition `running -> interrupted`; add an atomic Store operation publishing the interrupted Attempt before the blocked Run.
7. Add deterministic Run discovery and an explicit `RecoverInterruptedRuns` operation. It may only convert authoritative `running` work into paused state and must make zero model or tool calls.
8. Allow explicit continuation from either a failed or interrupted Attempt. Only failed Attempts participate in repair diagnosis and repair-attempt limits.
9. Add fault-injection E2E coverage for initial work and resumed work interrupted after persistence, then prove restart -> pause -> explicit same-Run continuation with Candidate preservation.
10. Record production/test delta, model-call change, deleted paths, threat boundary, and verification results.

## Required Behaviors

- A second composition over the same state root restores existing records with no copied in-memory object.
- Recovery never starts or resumes execution automatically.
- A running Attempt found after restart is classified as interrupted, not failed.
- Recovery is idempotent and leaves blocked/completed work unchanged.
- Explicit continuation preserves Run ID, Task Contract identity, Authority ID, lineage, and Candidate contents while creating Attempt N+1.
- Interrupted Attempts do not trigger the fact-isolated repair diagnoser and do not consume a repair-failure slot.
- Work, Authority, and Outcome identities remain distinct and cannot authenticate one another's records.
- Two independent state roots cannot restore each other's records.

## Stop Conditions

Stop and report instead of expanding scope if implementation requires:

- a new state machine or generic recovery manager;
- automatic execution during composition or startup;
- DPAPI, keychain, external database, or a replacement sandbox;
- importing the old Reasonix controller or recovery lifecycle;
- changing model, terminal, plugin, or sandbox execution mechanics;
- language-, file-format-, command-, or fixture-specific recovery rules.

## Verification

- Focused red/green tests for `recordauth`, `state`, `work`, `host`, `e2e`, and `cmd/aip`.
- Repeated focused AIP suite.
- `go test ./internal/aip/... ./cmd/aip -count=1`.
- `go test ./internal/aip/... -count=10`.
- `go vet ./internal/aip/... ./cmd/aip`.
- `go vet ./...`.
- `go test ./... -count=1`, with unrelated pre-existing failures reported exactly.
- `git diff --check` and clean-worktree confirmation after commits.

## Completion Rule

This stage is complete only when a fresh process can authenticate prior AIP state, convert abandoned running work to a user-resumable blocked state without executing anything, and continue the same Run explicitly. A passing unit count without that E2E behavior is insufficient.

## Status

Completed on 2026-09-04. See `docs/aip/AIP_CROSS_PROCESS_RECOVERY_STAGE_RESULT.zh-CN.md` for evidence and retained limitations.
