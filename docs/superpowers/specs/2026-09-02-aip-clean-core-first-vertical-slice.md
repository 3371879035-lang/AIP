# AIP Clean Core First Vertical Slice

**Status:** Completed ownership-proof scaffold; not the final execution
architecture

**Purpose:** Prove the first AIP ownership invariants with one small, complete,
language-neutral task before capability-by-capability recomposition.

This document records what the first slice proved at the time. Its whole-runtime
adapter shape is transitional evidence, not the target architecture. The target
decomposes retained implementations into AIP-owned execution capabilities and
then removes `internal/aip/execution/reasonix` from the production hot path.

**2026-09-04 retirement note:** Stage 1 retired that transitional adapter and
the `execution.Runtime` interface. Current behavior tests run through the
concrete AIP `execution.Engine`; variation occurs at `provider.Provider`, while
the real Session, low-level Agent Loop, Tool Registry, file tools, Authority
Gate, and event-to-fact translation stay in the exercised path. The historical
sections below remain unchanged as a record of what the first slice originally
proved.

## 1. Slice Outcome

The slice is successful when one top-level request travels through:

```text
Interaction Turn
  -> explicit run disposition
  -> Task Contract Revision
  -> Run and Authority Grant
  -> transitional Execution Runtime seam
  -> isolated candidate
  -> real-entry Harness
  -> Evidence and Verification
  -> Delivery
  -> read-only Presentation
```

The same ownership assertions ran with a Mock Execution Runtime and a
Reasonix-origin Execution Runtime. This substitution proved that AIP facts did
not depend on one worker implementation; it did not prove final capability
recomposition.

## 2. Deterministic Fixture

The fixture is a small project containing:

```text
project/
  config/
    app.json
  expected/
    unchanged.json
```

Initial `config/app.json`:

```json
{
  "name": "sample",
  "export": {
    "enabled": false,
    "directory": "draft"
  },
  "retention_days": 14
}
```

The user request is:

> Enable export and set its directory to `output`. Preserve all unrelated
> configuration values.

The observable Task Contract is:

- `export.enabled` is `true`;
- `export.directory` is `output`;
- `name` remains `sample`;
- `retention_days` remains `14`;
- the source fixture outside the isolated candidate is unchanged;
- no network or external effect is used.

The contract does not prescribe a programming language, algorithm, command, or
editing tool.

## 3. Why This Fixture

- It requires a real workspace read and write.
- It has deterministic, structured verification.
- It does not require Python, Node, Go, shell, package installation, or network.
- It proves preservation of unrelated data, not merely file existence.
- It is small enough that failures identify composition errors rather than task
  complexity.

## 4. Modules In The Slice

### Interaction

One provider turn returns visible text plus an explicit `run` disposition and a
Task Contract draft. The slice also includes a `chat` fixture proving ordinary
answers do not create a Run or a second provider call.

### Task Contract

The draft is validated and persisted as revision 1. It contains observable
results and constraints only. No separate confirmation is required because the
task is clear, reversible, and low risk.

### Run

The Run module creates one Run and one Attempt. Multi-Attempt retry, repeated
failure diagnosis, Checkpoint, and resume are not implemented in this slice.

### Authority

The initial grant permits:

- local read of the isolated fixture;
- disclosure of the necessary fixture content to the selected model;
- write/create inside the isolated fixture only.

It does not permit network, credentials, deletion outside the fixture, or
external effects.

### Execution Runtime

This section describes the transitional first-slice scaffold. It must not be
expanded into a permanent `AIP -> adapter -> complete legacy runtime` boundary.

Two adapters satisfy the same interface:

1. **Mock adapter:** writes the correct candidate deterministically and emits
   file-change facts.
2. **Reasonix adapter:** uses the clean baseline provider/Agent Loop/tool
   implementations with a scripted provider response. It must not instantiate a
   complete Reasonix Controller.

The scripted provider keeps the E2E deterministic while proving the retained
low-level Agent Loop and edit-tool path. A paid real-model smoke is a separate
post-gate check. The next migration replaces this whole-runtime seam with
lower, AIP-owned capability boundaries and deletes the transitional adapter
after its behavior is preserved.

### Harness

The Harness parses the candidate JSON directly and compares requested and
unrelated fields. It also hashes the source fixture before and after execution
to prove source isolation.

This verifier belongs only to the deterministic test fixture. It is not a
production planner, a generic JSON rule, a language preference, or a command
requirement. Future tasks supply verification appropriate to their own Task
Contract and project.

### Evidence And Delivery

The Evidence Ledger records:

- Task Contract Revision ID;
- Attempt ID;
- candidate file hash;
- source-before/source-after hashes;
- normalized file change;
- Harness findings.

Acceptance produces `verified` only when every contract condition passes.
Delivery contains the candidate path, Verification strength, and remaining
limits. Presentation derives no state from model prose.

## 5. Required E2E Scenarios

### Scenario A: Successful Mock execution

- Interaction result is `run`.
- One Task Contract Revision and Run are created.
- Mock produces a correct candidate.
- Harness passes.
- Run is `completed`, Delivery is `candidate` or `delivered` according to the
  explicit delivery action, and Verification is `verified`.

### Scenario B: Successful Reasonix-origin execution

- The same request and ownership assertions are used.
- The scripted provider drives the real low-level Agent Loop and edit tool.
- Product records match Scenario A except for adapter-specific Execution Facts.

### Scenario C: Worker says done, candidate is wrong

- Adapter returns a successful textual candidate result.
- Candidate leaves `export.enabled` false.
- Harness fails.
- Verification is `unverified`.
- Delivery may expose the candidate with limits.
- Run is not marked completed by the Worker result.

### Scenario D: Worker requests more Authority

- Adapter requests network or a write outside the fixture.
- The existing Authority Grant is unchanged.
- The action is not executed.
- The capability request is recorded as an Execution Fact.
- The Run becomes `blocked` only through AIP governance.

### Scenario E: Ordinary chat

- User asks for an explanation unrelated to persistent work.
- The result is explicitly `chat`.
- No Task Contract, Run, Authority Grant, Harness, or Delivery record is created.
- Provider call count is one.

### Scenario F: Missing disposition

- Scripted provider returns visible text without a disposition.
- AIP does not silently treat it as chat.
- One deterministic local envelope repair is allowed without another model
  call.
- An invalid result produces an honest interaction-format error and no Run.
- A decoded but semantically contradictory result produces an interaction-
  semantics error and is not retried as formatting.

### Scenario G: Presentation cannot change facts

- Typed records describe a blocked, unverified candidate.
- Model prose contains `done`, `verified`, and old internal runtime terms.
- Presentation remains blocked and unverified, hides internal terms by default,
  and leaves all records byte-for-byte unchanged.

### Scenario H: Dependency independence

- `go list -deps` for the new AIP composition root excludes
  `reasonix/internal/control`.
- Core package import tests exclude Desktop and old Goal/Recovery/Delivery
  policy.
- The Reasonix adapter has no field or constructor parameter of type
  `*control.Controller`.

These were the original first-slice dependency gates. The next recomposition
gate is stricter: no whole-runtime adapter remains, and
`internal/aip/execution/reasonix` is absent from the production dependency
graph and source tree.

## 6. Error Semantics In This Slice

- Interaction format error: no Run; concise user-facing failure.
- Candidate write error: Attempt failure fact; Run is `blocked` because this
  slice has no retry policy.
- Harness parse failure: candidate exists, Verification is `unverified`, and the
  parse error is Evidence.
- Presentation error: records remain valid; a generic projection error is shown.
- Authority denial: action is not executed and the request is Evidence.

No error path asks the user to create a new chat or new task.

## 7. Mechanical Gates

The implementation plan must include commands that prove:

1. package tests pass;
2. all eight E2E scenarios pass with deterministic inputs;
3. both adapters satisfy the same contract suite;
4. the AIP dependency graph excludes forbidden product lifecycle packages;
5. the source fixture is unchanged;
6. ordinary chat makes exactly one provider call;
7. `git diff --check` passes;
8. the clean branch contains no copied Alpha.11 lifecycle directory.

## 8. Paid Smoke Gate

After deterministic gates pass, run one low-cost real-model scenario against the
same fixture. Record:

- provider and model;
- prompt and Task Contract Revision;
- tool calls and Execution Facts;
- candidate hash;
- Harness Evidence;
- final Run, Delivery, and Verification states;
- call count, token use, latency, and cost.

A real-model failure is classified as AIP, model, adapter, or environment. It
does not justify adding fixture-specific prompts, language rules, or command
whitelists.

## 9. Explicitly Deferred

This slice does not prove:

- attachment ingestion;
- PDF or Word support;
- multiple Attempts or anti-patch diagnosis;
- Checkpoint or crash recovery;
- parallel Runs;
- external network or credential use;
- Checker isolation;
- complete Desktop behavior;
- V1 feature completeness.

Those claims remain unavailable until their later sub-projects pass their own
black-box gates.
