# AIP V1 L1 Alignment Revision and Attribution Plan

> **Implementation mode:** inline execution after the user-approved interaction
> evaluation design. This plan covers only the non-MoE and non-RL first-version
> gap discovered during source audit.

## Goal

Make a complex-task L1 understanding checkpoint actionable without trying to
make the selected model understand the task correctly by force.

The runtime must:

1. publish the model's plain-language interpretation before execution;
2. accept one free-text user correction;
3. preserve that correction as user-authored semantic evidence;
4. recompile the task semantics once and publish the revised interpretation;
5. execute only after the user confirms the revised interpretation; and
6. make the evaluator report AIP runtime behavior separately from model task
   quality and environment prerequisites.

This is intentionally a **pre-freeze semantic revision**. The first
`FrozenTask` is created only after the corrected interpretation is confirmed;
there is no earlier frozen task to invalidate. The artifacts retain the
aborted initial semantic proposal and link it to the final frozen task.

## Current Finding

`TaskFreezer.Freeze` currently writes `l1-understanding.json` and accepts a
typed correction in `askL1UnderstandingConfirmation`. For every non-confirming
answer, however, it writes `revision-requested` and stops with
`understanding-revision-required`. The Desktop already supports a typed answer,
so this is an AIP workflow gap rather than a UI or selected-model defect.

## Implementation Steps

### 1. Correct the design record

**Files**

- Modify: `docs/superpowers/specs/2026-08-27-aip-v1-interaction-evaluation-design.md`
- Modify: `docs/superpowers/plans/2026-08-27-aip-v1-l1-alignment-revision.md`

Update the wording from “new FrozenTask revision” to “pre-freeze semantic
revision followed by the first FrozenTask”. This keeps the public design and
the actual state machine honest.

### 2. Add a bounded correction receipt and semantic re-alignment helper

**Files**

- Modify: `internal/aip/native/task_freezer.go`
- Modify: `internal/aip/native/l1_understanding.go`
- Test: `internal/aip/native/l1_understanding_test.go`
- Test: `internal/aip/native/task_freezer_test.go` or the closest existing
  native freezer test file

Introduce a small typed internal receipt, for example:

```go
type l1UnderstandingCorrectionReceipt struct {
    Version              string `json:"version"`
    Round                int    `json:"round"`
    InitialIntentID      string `json:"initial_intent_id"`
    InitialSemanticHash  string `json:"initial_semantic_hash"`
    UserCorrection       string `json:"user_correction"`
    RevisedRequestHash   string `json:"revised_request_hash"`
    Status               string `json:"status"`
}
```

Use a deterministic helper to form the re-alignment input:

```text
<original user request>

[User correction to AIP's understanding; same task]
<typed correction>
```

The helper is an input to the existing typed Aligner, not a new planner or an
unbounded self-reflection loop.

Acceptance behavior:

- `理解一致，继续`: preserve existing behavior.
- typed correction: save the initial publication, correction receipt, revised
  raw semantic source, revised idea brief/frame/draft, publish the revised L1
  understanding, then ask once more.
- the literal `有偏差，暂停本轮`, an empty response, or a second non-confirming
  response: stop honestly in `needs_input`; do not freeze, write code, or loop.

Only the corrected request is allowed to reach `graph.FreezeTask`. The
original raw request and initial proposal stay in append-only artifacts for
audit. The correction must be passed through the parent L1 typed call prompt,
so it is visible to the continuing parent task session without exposing an
execution transcript to any checker.

### 3. Preserve correction state in the parent-turn evidence surface

**Files**

- Modify: `internal/control/aip_coordinator.go` only if an explicit
  user-reply recording callback is required after audit.
- Modify: `internal/aip/native/task_freezer.go`
- Test: `internal/control/aip_coordinator_test.go` if the parent history is
  deliberately extended.

Do not add a second Controller, session, or AIP state root. If a correction
needs to be appended to the parent conversation, add exactly one narrow
callback on `AIPRunRequest` that records the user-originated correction; do not
record internal structured prompts or private role outputs. If the existing
typed parent L1 prompt already preserves the correction adequately, leave the
Controller interface unchanged and prove that through the resulting artifact
chain instead.

### 4. Extend HCI10 attribution, not semantic correctness grading

**Files**

- Modify: `internal/aip/interactioneval/types.go`
- Modify: `internal/aip/interactioneval/runner.go`
- Modify: `internal/aip/interactioneval/oracle.go`
- Modify: `internal/aip/interactioneval/report.go`
- Modify: `internal/aip/interactioneval/scenarios.go`
- Test: `internal/aip/interactioneval/oracle_test.go`
- Test: `internal/aip/interactioneval/runner_test.go` (or closest runner test)

Add an explicit L1 alignment disposition:

```go
type L1AlignmentOutcome string

const (
    L1AlignmentNotRequired     L1AlignmentOutcome = "not-required"
    L1AlignmentExposedConfirmed L1AlignmentOutcome = "exposed-confirmed"
    L1AlignmentExposedCorrected L1AlignmentOutcome = "exposed-corrected"
    L1AlignmentMissing          L1AlignmentOutcome = "missing"
    L1AlignmentCorrectionLost   L1AlignmentOutcome = "correction-lost"
)
```

Add redacted alignment evidence to `TrialEvidence`: whether an understanding
was published, whether a correction was received, whether a semantic revision
was compiled, and the final semantic/frozen-task hashes. Never store hidden
intent, model private reasoning, provider payloads, or a hidden acceptance
asset in the public receipt.

Add a scripted answer queue to `ScenarioVariant` so the existing natural
variant `05c` can answer:

1. a free-text correction to the first `aip-understanding-*` ask; then
2. `理解一致，继续` to the revised ask.

The evaluator must not label the initial model interpretation wrong or right.
It only checks that AIP exposed it, accepted the correction, retained the
corrected semantic chain, and did not enter the Agent Loop before final
confirmation.

### 5. Test first, then implement

Create the following red tests before the production edits:

1. Typed correction produces `l1-understanding-initial.json`, a correction
   receipt, revised semantic artifacts, and a second L1 confirmation request.
2. The final frozen task is derived only after the second confirmation.
3. A literal pause choice and a second correction terminate without execution
   or an unbounded model loop.
4. The evaluator scores missing understanding publication and lost correction
   as AIP failures, but scores an unverified model implementation with a
   correct corrected-alignment chain as an AIP pass plus a model finding.
5. Scenario `05d` consumes the two scripted answers in order and records
   `exposed-corrected`.
6. Existing direct/clear tasks retain their zero-extra-L1 behavior.

### 6. Free verification sequence

Run in this order, preserving exit codes and duration:

```powershell
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./internal/aip/native ./internal/aip/interactioneval -count=1 -v
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./internal/aip/... ./internal/aipcli -count=1 -timeout 12m
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./... -count=1 -timeout 12m
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' vet ./...
```

Then run the existing Desktop, frontend, Node, PowerShell, pytest, encoding,
and `git diff --check` checks that are available in the repository. Long tests
must show progress or be stopped and diagnosed; no silent multi-hour command
is a pass.

### 7. Stop point and attribution report

After free verification, generate only a preflight HCI10 report. Do not make a
paid provider call without a current user-approved budget. Any later live trial
must report all five axes:

1. AIP runtime status;
2. L1 alignment visibility/correction result;
3. model task verification result;
4. environment/human prerequisite status; and
5. Host constraint impact.

MoE and reinforcement-learning remain out of this plan.

## Completion Criteria

- A user can correct a complex-task L1 summary once without restarting a
  separate chat or silently changing the task.
- AIP never writes code before the corrected summary is confirmed.
- AIP does not claim a model understood the task merely because a user was
  offered a correction control.
- HCI10 can prove an AIP correction-path defect independently of selected-model
  coding quality.
- Clear tasks remain thin, with no default extra L1 or L2 model call.
