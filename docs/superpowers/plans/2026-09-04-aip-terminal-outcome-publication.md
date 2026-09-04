# AIP Terminal Outcome Publication Plan

## Status

Completed on 2026-09-04 by commits `3ca7b36f4` and `e6a0b54a6`. The focused and repeated AIP suites pass. Full-repository failures remain outside this stage and are recorded in the stage result.

## Goal

Eliminate the transaction window where a Run becomes `completed` or verification-blocked before its Delivery candidate is durable.

## Ownership Rule

- Outcome Governor creates Acceptance and Delivery facts.
- Work Governor creates the Run terminal or blocked successor.
- State Store publishes those already-decided records atomically in dependency order.
- The Run successor is the commit record and is written last.
- Host coordinates the existing owners but does not invent a second delivery state.

## Implementation

1. Add a failing State test for one operation that validates and publishes Delivery before the Run successor.
2. Make publication retry-safe: an already matching Delivery may be reused after interruption; a mismatching record or stale Run must fail closed.
3. Replace the Host production sequence `SaveRun -> SaveDeliveryCandidate` with the single terminal-outcome publication.
4. Add an E2E invariant: whenever a returned Run is completed or verification-blocked, its referenced Acceptance and returned Delivery are already loadable.
5. Confirm no Worker, Harness, model, permission, sandbox, or task-contract behavior changes.

## Stop Conditions

Stop instead of expanding scope if this requires a new transaction database, second Run/Delivery state, old Reasonix recovery path, or automatic Worker retry.

## Verification

- Focused State, Host, Outcome, and E2E tests.
- Repeated AIP tests.
- AIP and full-repository vet.
- Full-repository tests with unrelated failures reported.
- `git diff --check`.

## Completion Rule

No authoritative terminal or verification-blocked Run may be published unless its Delivery candidate is already durable and authenticated.
