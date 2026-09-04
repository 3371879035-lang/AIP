# AIP Attempt Continuity Owner Transfer Implementation Plan

**Goal:** Make execution failure an AIP execution fact, finish only the current
Attempt, block the Run, and continue the same Run with a new Attempt without
letting the retained Agent Loop decide product termination.

**Architecture:** `TurnHost.HandleTurn` remains the single top-level entry.
Work Governor remains the only creator of Run and Attempt transitions. A
continuation request carries the existing Run ID; the Host restores the
authenticated Task Contract, Run, Authority, and latest Attempt, asks Work
Governor to resume that lineage, snapshots the previous isolated workspace into
the next Attempt, and invokes the same concrete Execution Engine. Provider and
tool errors become typed execution facts. They do not create Acceptance or
Delivery records.

**Tech stack:** Existing Go AIP packages only. No new model call, Agent,
Controller, sandbox, permission system, language rule, command allowlist, or UI
path.

## Frozen Scope

This plan transfers only execution-failure and same-Run continuation ownership.
It does not implement Terminal, Git, MCP/plugins, document extraction, repeated
failure diagnosis, Task Contract correction, parallel scheduling, Desktop/CLI
product migration, or product identity.

Terminal migration is intentionally deferred. The retained Windows Bash path is
explicitly unwrapped (`internal/sandbox/seatbelt_windows.go`), so wiring it into
the current root-scoped Authority would either make the Authority claim false or
restore the legacy product permission owner. Both violate the approved stop
conditions.

## Owner Transfer Declaration

```text
replaces:
  Engine errors escaping TurnHost with a persisted running Attempt and Run
  the absence of a same-Run continuation path

new owner:
  work.Governor for Attempt/Run transitions
  host.TurnHost for sequencing one continuation through the existing AIP entry

retained implementation:
  execution.Engine, provider, Session, low-level Agent Loop, candidate copier,
  authenticated state Store, Authority Grant, Harness, Acceptance and Delivery

exit proof:
  provider/loop failure persists an execution_error Evidence record
  the current Attempt becomes failed while the Run becomes blocked
  no Acceptance or Delivery is created for that failed Attempt
  continuation restores the same Run lineage and immutable Task Contract and
  Authority, creates attempt N+1, and preserves the prior candidate bytes
  a successful continuation can complete that same Run
```

## Task 1: Pin The Current Failure With Failing Tests

- Add an Engine test proving a provider failure is returned as
  `FactExecutionError`, not as a product-level Go error.
- Add a Work Governor test proving only a blocked Run can resume, exactly one
  next Attempt is appended, and immutable Run identity is unchanged.
- Add a Candidate test proving continuation copies the failed Attempt workspace
  into a distinct next-Attempt workspace without touching the source project.
- Add an E2E test proving the current implementation leaves a running Attempt
  and Run after provider failure. Run the tests and preserve the expected
  failure output before production edits.

## Task 2: Add The Missing Work Transitions

- Add `Governor.ResumeRun` returning one authenticated running Run successor and
  its newly linked running Attempt.
- Tighten `ValidateRunSuccessor` so only supported status transitions and an
  exact one-Attempt append during blocked-to-running resumption are valid.
- Add `CandidateFactory.Continue` to snapshot the previous failed Attempt's
  isolated workspace into the next Attempt. Reuse the existing rooted copy and
  tree-hash implementation; do not create a second workspace mechanism.
- Run focused Work and Candidate tests.

## Task 3: Persist Failure And Resumption As One Governed Change

- Add Store operations dedicated to:
  - publishing a failed Attempt plus blocked Run;
  - publishing a resumed Run plus its new running Attempt.
- The Run version is the authoritative commit point. If an identical Attempt
  record was durably written before interruption, a retry may verify and reuse
  it; a different orphan record must fail closed.
- Update loading so a requested Attempt sequence must be linked by the latest
  authoritative Run.
- Add interrupted-write and stale-writer tests before changing Host behavior.

## Task 4: Transfer TurnHost Failure And Continue Semantics

- Extend `TurnRequest` with an optional continuation Run ID. It is handled
  inside `HandleTurn`; do not add a second top-level execution entry.
- On a new Run, record all execution facts first. If an execution-error fact is
  present, use Work Governor and Store to fail the Attempt and block the Run.
- Return a concise blocked Presentation with `unverified` and `DeliveryNone`.
  Do not call Harness, Acceptance, or Delivery for an execution-failed Attempt.
- On continuation, restore the authenticated records, require a blocked Run and
  failed latest Attempt, resume the same lineage, continue the candidate, and
  execute through the same internal path used by a new Run.
- Do not run the Interaction Decider again for a structured continuation and do
  not create a new Task Contract, Authority Grant, or Run ID.

## Task 5: Prove Ownership And Record The Result

- Add E2E assertions that one Attempt failure is not Run failure, Worker prose
  cannot terminate the Run, and successful Attempt 2 completes the original Run.
- Assert the source project remains byte-identical and Attempt 2 starts from
  Attempt 1's candidate bytes.
- Run focused tests, repeated AIP tests, `go vet`, `git diff --check`, and the
  full repository suite with unchanged failures attributed explicitly.
- Record production line delta, model-call delta, owner count, Terminal stop
  condition, and remaining continuity gaps in a Stage result document.

## Acceptance

- One execution failure cannot leave the persisted AIP work falsely running.
- One failed Attempt cannot independently make the Run failed or completed.
- Continue creates no new Run and no replacement Authority or Task Contract.
- Failed work has Evidence but no Acceptance or Delivery claim.
- Successful continuation can reach Harness, Acceptance, candidate Delivery,
  and Run completion through the existing AIP owners.
- No legacy Controller, Runtime, permission Gate, or product lifecycle returns
  to the Clean Core dependency graph.
- The whole continuity ledger row remains open until crash fault injection,
  Checkpoint payload restoration, repeated-failure diagnosis, and shipped UI
  continuation are implemented.
