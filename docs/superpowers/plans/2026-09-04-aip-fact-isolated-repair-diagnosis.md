# AIP Fact-Isolated Repair Diagnosis Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prevent a third write after two matching execution failures until an AIP-owned, fact-isolated diagnosis determines whether another local code attempt is justified.

**Architecture:** `TurnHost.HandleTurn` remains the only top-level entry and `work.Governor` remains the only Run/Attempt state owner. A narrow AIP diagnosis capability directly consumes the retained Provider interface and receives only the confirmed Task Contract plus authenticated public failure evidence. The diagnosis cannot grant Authority, mutate work, complete a Run, or deliver a candidate.

**Tech Stack:** Existing Go provider, AIP Work/State/Outcome/Host packages, strict required-tool protocol, deterministic tests.

---

## Frozen Scope

- Trigger only before Attempt 3 when Attempts 1 and 2 both failed with the same normalized execution-failure fingerprint.
- Add only `RepairScope` and `PatchMetrics` as public diagnosis data concepts; request packet and decoder details stay inside the diagnosis package.
- One diagnosis Provider call at the trigger; no default call for Chat, Explore, Attempt 1, Attempt 2, or nonmatching failures.
- Only `local` may authorize Attempt 3 in this slice.
- `no-change`, `structural`, `non-code`, `semantic`, and `unknown` keep the same Run blocked with a concise AIP presentation. Structural replanning, environment remediation, Task Contract correction, and one-time read-only inspection remain later owner transfers.
- Do not import Alpha.11 GraphRunner, Outcome Critic, Builder context, method rationale, shared memory, user preference, hidden acceptance, or a complete legacy Runtime.

## Owner Transfer Declaration

```text
replaces:
  unconditional blocked-to-running continuation after two matching failures

new owner:
  AIP TurnHost trigger policy
  AIP diagnosis capability for one fact-isolated recommendation
  Work Governor for all resulting Run/Attempt transitions

retained implementation:
  provider transport, authenticated State Store, Evidence records,
  candidate isolation, existing same-Run continuation

exit proof:
  Attempt 3 cannot be created before diagnosis
  diagnosis input excludes Worker messages and method narrative
  diagnosis cannot widen Authority or create Run/Acceptance/Delivery
  invalid diagnosis fails closed without a write
```

## Task 1: Pin The Anti-Patch Gate [completed]

- Add an E2E script with two matching failures and a third successful write turn.
- Prove the current Host reaches the third execution without diagnosis.
- Add a negative assertion that a non-local or malformed diagnosis leaves the Run blocked and does not call the execution Provider again.
- Commit the failing tests before production code.

## Task 2: Form The Narrow Diagnosis Capability [completed]

- Create `internal/aip/diagnosis/diagnosis.go` with `RepairScope`, `PatchMetrics`, input construction from filtered Evidence, and strict validation.
- Create `internal/aip/diagnosis/provider.go` with one required `aip_submit_repair_diagnosis` tool call.
- The schema returns `scope`, a short evidence-grounded explanation, and a next step.
- Reject visible text, mixed/multiple tool calls, unknown fields, invalid scope, empty explanation, incomplete streams, and stream errors without retry.
- Tests must inspect the outbound request and prove it contains Contract, failure facts, public diffs, metrics, and Evidence IDs while excluding Worker output and unrelated tool output.

## Task 3: Load Authenticated Attempt Evidence [completed]

- Add `state.Store.LoadAttemptEvidence` that loads only an Attempt linked by the latest authoritative Run.
- Enumerate authenticated Evidence records in deterministic ID order, filter by Attempt ID, and validate each against the same Contract/Run/Attempt lineage.
- Reject unlinked Attempts, modified Evidence, duplicate IDs, and path tricks.
- Do not add a second evidence index or persistence format.

## Task 4: Persist Diagnosis As Evidence [completed]

- Extend the existing Outcome Evidence union with `SourceDiagnosis` and one diagnosis payload.
- Add `OutcomeGovernor.RecordDiagnosis`; it binds the result to the current blocked Run and failed Attempt just like other Evidence.
- Update authenticated wire encoding, restoration, validation, and clone behavior.
- Diagnosis Evidence must not count as Harness verification and cannot be consumed as an Acceptance pass.

## Task 5: Gate Third-Write Continuation [completed]

- Add the diagnosis capability as a narrow Host dependency and compose it directly from the existing Execution Provider.
- In `handleContinuation`, load the last two failed Attempts before calling `ResumeRun` or `CandidateFactory.Continue`.
- If their normalized failure fingerprints match, load only their authenticated public Evidence and call diagnosis once.
- Persist the diagnosis against Attempt 2.
- Continue only for `local`; otherwise return the existing blocked Run with `unverified` and `DeliveryNone`.
- Invalid output/provider failure also keeps the Run blocked and creates no Attempt 3.

## Task 6: Verify And Record [completed]

- Prove matching failures require diagnosis, local diagnosis permits exactly one Attempt 3, and all other scopes prohibit the write.
- Prove different failures do not falsely claim a repeated-failure diagnosis in this slice.
- Prove replacing the execution worker with a mock does not change AIP policy.
- Run focused tests, all AIP tests, ten repeated AIP runs, `go vet`, `git diff --check`, and the full repository suite.
- Record code delta, triggered model-call delta, old path removed, authoritative owner count, and remaining routes in a stage result document.

## Acceptance

- No third write after two matching failures occurs without a valid persisted diagnosis.
- The diagnosis sees facts, not the executing model's self-explanation.
- Only AIP policy interprets the diagnosis; the diagnosis model cannot authorize itself.
- `local` grants no new filesystem/network/credential capability and preserves the existing Authority ID.
- Non-local and invalid results remain blocked in the same Run with no new Attempt.
- No GraphRunner, extra Agent, graph node, permission framework, sandbox, language rule, or complete legacy Runtime is added.
