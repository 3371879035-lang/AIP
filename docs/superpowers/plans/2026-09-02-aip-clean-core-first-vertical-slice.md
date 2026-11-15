# AIP Clean Core First Vertical Slice Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Prove, with one small language-neutral edit and eight deterministic anti-shell scenarios, that AIP owns interaction, persistent work, authority, evidence, verification, delivery, and user-facing meaning while Reasonix-origin code is only an execution implementation.

**Architecture:** Build a new Clean Core on the unmodified Reasonix v1.19.5 baseline. A thin `TurnHost` sequences deep owner modules; it does not become a second Controller. The execution seam has two implementations: a deterministic Mock and a Reasonix adapter that constructs only the existing Provider, `agent.Agent`, Session, tool Registry, workspace-bound file tools, and `agent.Gate`. Typed records, never Worker prose, determine Run, Verification, Delivery, and Presentation.

**Tech Stack:** Go 1.25 with toolchain Go 1.26.5, existing `internal/provider`, `internal/agent`, `internal/tool`, `internal/tool/builtin`, `internal/sandbox`, standard-library JSON/filesystem primitives, and Go tests. No new dependency, sandbox, permission framework, controller, language runtime, or frontend is introduced.

---

## Frozen Scope

Implementation must obey these documents:

- `CONTEXT.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-recomposition-design.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-first-vertical-slice.md`

This plan implements only the first vertical slice. It explicitly does **not** implement attachment ingestion, Word/PDF/image parsing, multiple Attempts, anti-patch diagnosis, Checkpoint/resume, parallel Runs, external network or credential use, Checker isolation, Desktop integration, installation, branding, memory, feedback learning, MoE, reinforcement learning, or multi-agent orchestration.

Stop and report instead of expanding scope if implementation appears to require:

- importing `reasonix/internal/control` into any new AIP package;
- constructing or retaining a complete Reasonix Controller;
- replacing the current sandbox or Agent Loop;
- adding a second permission interpretation;
- adding language-, version-, command-, or fixture-specific production policy;
- allowing Worker text to write Run, Verification, Delivery, or Presentation state;
- copying Alpha.11 lifecycle packages into Clean Core.

## Module Map

The first slice adds these focused modules:

| Module | Owns | Must not own |
|---|---|---|
| `internal/aip/interaction` | explicit top-level disposition and visible answer from one provider turn | Run, Authority, completion |
| `internal/aip/work` | immutable Task Contract revisions, Run and Attempt transitions, candidate workspace creation | model/tool execution, verification |
| `internal/aip/authority` | capability grant and compilation to the existing `agent.Gate` | sandbox enforcement, Run state |
| `internal/aip/execution` | narrow Runtime port and execution-fact vocabulary | product completion, delivery |
| `internal/aip/execution/reasonix` | adapter over existing low-level Agent Loop and workspace tools | Controller, approval policy, Run state |
| `internal/aip/outcome` | Evidence ledger, Harness findings, Verification and Delivery records | execution or UI mutation |
| `internal/aip/state` | atomic filesystem persistence of typed owner records | policy or inferred state |
| `internal/aip/presentation` | read-only user view derived from typed records | writes or inference from Worker prose |
| `internal/aip/host` | order of calls across owners | a second copy of any owner's state machine |
| `cmd/aip` | Clean Core composition only | old CLI/Controller lifecycle |

One hypothetical adapter is designed at the `execution.Runtime` seam. It becomes a real seam only when both the Mock and Reasonix implementations pass the same contract suite.

## Core Type Contracts

Implement these shapes without adding lifecycle fields to `execution.Result`:

```go
// internal/aip/interaction/interaction.go
type Disposition string

const (
    Chat    Disposition = "chat"
    Explore Disposition = "explore"
    Clarify Disposition = "clarify"
    Run     Disposition = "run"
)

type Result struct {
    Disposition Disposition       `json:"disposition"`
    Message     string            `json:"message"`
    Contract    *work.ContractDraft `json:"task_contract,omitempty"`
}
```

```go
// internal/aip/work/records.go
type ContractDraft struct {
    Goal                string   `json:"goal"`
    ObservableResults   []string `json:"observable_results"`
    Constraints         []string `json:"constraints,omitempty"`
    NonGoals            []string `json:"non_goals,omitempty"`
    UnresolvedDecisions []string `json:"unresolved_decisions,omitempty"`
}

type TaskContractRevision struct {
    ID        string        `json:"id"`
    TaskID    string        `json:"task_id"`
    Revision  int           `json:"revision"`
    CreatedAt time.Time     `json:"created_at"`
    Draft     ContractDraft `json:"draft"`
}

type RunState string
const (
    RunRunning   RunState = "running"
    RunBlocked   RunState = "blocked"
    RunFailed    RunState = "failed"
    RunCancelled RunState = "cancelled"
    RunCompleted RunState = "completed"
)

type AttemptState string
const (
    AttemptRunning AttemptState = "running"
    AttemptFailed  AttemptState = "failed"
    AttemptEnded   AttemptState = "ended"
)
```

`TaskContractRevision` intentionally has no language, framework, algorithm, file, or command field. Fixture paths belong to the authorized workspace and Harness input, not user meaning.

```go
// internal/aip/authority/authority.go
type Capability string
const (
    ReadLocal       Capability = "READ_LOCAL"
    DiscloseToModel Capability = "DISCLOSE_TO_MODEL"
    SendToNetwork   Capability = "SEND_TO_NETWORK"
    UseCredential   Capability = "USE_CREDENTIAL"
    WriteOrDelete   Capability = "WRITE_OR_DELETE"
    ExternalEffect  Capability = "EXTERNAL_EFFECT"
)

type Grant struct {
    ID           string       `json:"id"`
    RunID        string       `json:"run_id"`
    Capabilities []Capability `json:"capabilities"`
    ReadRoots    []string     `json:"read_roots"`
    WriteRoots   []string     `json:"write_roots"`
}
```

```go
// internal/aip/execution/runtime.go
type Runtime interface {
    Execute(context.Context, Request) (Result, error)
}

type Request struct {
    RunID        string
    AttemptID    string
    Workspace    string
    Contract     work.TaskContractRevision
    Authority    authority.Grant
}

type Result struct {
    Facts         []Fact
    CandidateRoot string
    WorkerMessage string
}
```

`execution.Result` must not contain Run state, Verification strength, Delivery status, approval, acceptance, or user-facing result semantics.

```go
// internal/aip/outcome/outcome.go
type VerificationStrength string
const (
    Verified          VerificationStrength = "verified"
    PartiallyVerified VerificationStrength = "partially_verified"
    Unverified        VerificationStrength = "unverified"
)

type DeliveryStatus string
const (
    DeliveryNone      DeliveryStatus = "none"
    DeliveryCandidate DeliveryStatus = "candidate"
    Delivered         DeliveryStatus = "delivered"
)
```

## Deterministic Fixture

Create this exact source fixture under `internal/aip/e2e/testdata/app-config/source/`:

```text
config/app.json
expected/unchanged.json
```

`config/app.json`:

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

`expected/unchanged.json`:

```json
{
  "name": "sample",
  "retention_days": 14
}
```

The Harness checks values by parsing JSON. It must not require Python, Node, Go commands, shell, a particular edit tool, or textual formatting.

## Task 0: Reconfirm The Frozen Baseline

**Files:**
- Verify only; no file changes.

- [ ] **Step 1: Confirm branch, revision, and clean state**

Run:

```powershell
git branch --show-current
git rev-parse HEAD
git status --short
```

Expected:

```text
aip-clean-core-design
df395b4ec1dccc2b13c6c09b49e6b536054356d3
```

`git status --short` must be empty before implementation.

- [ ] **Step 2: Re-run the clean low-level implementation tests used by the slice**

Run:

```powershell
go test ./internal/provider/... ./internal/tool/... ./internal/agent/... ./internal/sandbox/...
```

Expected: PASS. Record any baseline failure before writing AIP code; do not mask it in the new modules.

- [ ] **Step 3: Confirm no Clean Core production tree exists yet**

Run:

```powershell
Test-Path internal/aip
```

Expected: `False`.

## Task 1: Implement Explicit Interaction Results With Deterministic Envelope Repair

**Files:**
- Create: `internal/aip/interaction/interaction.go`
- Create: `internal/aip/interaction/provider.go`
- Create: `internal/aip/interaction/interaction_test.go`
- Create: `internal/aip/interaction/provider_test.go`
- Create: `internal/aip/work/contract.go`
- Create: `internal/aip/work/contract_test.go`

- [x] **Step 1: Write failing validation tests**

Cover:

- `chat` requires a non-empty `message` and forbids a Task Contract;
- `run` requires a valid Task Contract and no unresolved decisions;
- `explore` cannot carry write Authority or a persistent Run record;
- `clarify` contains exactly one unresolved decision;
- unknown or empty disposition is invalid;
- Contract fields cannot encode implementation choices as first-class fields because those fields do not exist in the type.

Run:

```powershell
go test ./internal/aip/interaction ./internal/aip/work -run 'TestValidate' -count=1
```

Expected: FAIL because the packages and validators do not exist.

- [x] **Step 2: Implement the smallest typed result and validators**

Add `work.ValidateDraft` and `interaction.Validate`. Do not inspect keywords in the user's text. Validate structure only.

- [x] **Step 3: Write failing one-call and protocol-enforcement tests**

Use `internal/agent/testutil.MockProvider` with a final tool call named `aip_submit_turn`. The tool arguments contain the entire `interaction.Result`, including the visible `message`. Assert:

- a valid chat consumes exactly one provider call;
- a valid run consumes exactly one provider call;
- the provider request names `aip_submit_turn` as the required tool;
- mixed text/tool output, unknown or multiple calls, partial streams, and a
  missing completion marker return `ErrInteractionFormat`;
- a single surrounding JSON code fence may be repaired locally without another
  model call;
- malformed JSON returns `ErrInteractionFormat`, while decoded semantic
  contradictions return `ErrInteractionSemantics`; neither creates work.

- [x] **Step 4: Implement `ProviderDecider`**

Send one `provider.Request` containing the user message and one internal schema:

```json
{
  "name": "aip_submit_turn",
  "description": "Return the user-visible answer and the explicit AIP disposition for this turn.",
  "parameters": {
    "type": "object",
    "properties": {
      "disposition": {"enum": ["chat", "explore", "clarify", "run"]},
      "message": {"type": "string"},
      "task_contract": {"type": "object"}
    },
    "required": ["disposition", "message"]
  }
}
```

The single request performs semantic judgment and names `aip_submit_turn` as a
transport-neutral required tool. OpenAI-compatible, Anthropic-compatible, and
Responses adapters compile this into their native `tool_choice` shapes. AIP
then requires exactly one completed matching call and a normal stream end. The
only allowed repair is deterministic local removal of one JSON code fence;
there is no second provider call.

- [x] **Step 5: Run tests and commit**

Run:

```powershell
go test ./internal/aip/interaction ./internal/aip/work -count=1
git diff --check
git add internal/aip/interaction internal/aip/work
git commit -m "feat(aip): add explicit interaction disposition"
```

Expected: PASS; commit contains no Run, Authority, or execution implementation.

## Task 2: Add Persistent Work Records And Candidate Isolation

**Implementation correction:** persistence is introduced with each record's
owner, not ahead of it through a generic `any` API. Task 2 therefore persists
only Task Contract, Run, and Attempt records. Authority persistence is added
with Task 3 and Evidence, Verification, and Delivery persistence with Task 5.
This preserves one owner per fact and prevents `state.Store` from becoming an
alternate authority that accepts arbitrary JSON-shaped state.

**Files:**
- Create: `internal/aip/work/records.go`
- Create: `internal/aip/work/transitions.go`
- Create: `internal/aip/work/candidate.go`
- Create: `internal/aip/work/records_test.go`
- Create: `internal/aip/work/transitions_test.go`
- Create: `internal/aip/work/candidate_test.go`
- Create: `internal/aip/work/candidate_windows_test.go`
- Create: `internal/aip/state/store.go`
- Create: `internal/aip/state/store_test.go`
- Create: `internal/aip/state/store_windows_test.go`
- Create: `internal/aip/state/atomic_process_test.go`

- [x] **Step 1: Write failing record-invariant tests**

Prove:

- revision 1 is immutable after persistence;
- one Run links record IDs instead of embedding mutable copies;
- Attempt failure does not automatically transition the Run to `failed`;
- only AIP transition functions can set `blocked`;
- a different Governor cannot reclaim persisted records through restore;
- records restored by the owning Governor are authenticated against JSON tampering;
- Task Contract identity binds its complete immutable meaning, not only its
  display revision number;
- Run lineage is unique and inherited by Attempt and Candidate records;
- Run, Delivery, and Verification remain separate types.

`RunCompleted` is deliberately not implemented in Task 2. The Evidence-backed
Acceptance owner introduced by Task 5 is the only module allowed to enable that
transition; `work` must not create a temporary boolean Acceptance authority.

- [x] **Step 2: Write failing persistence tests**

Use a temporary state root and require these paths:

```text
runs/<run-id>/task-contract-0001.json
runs/<run-id>/run-v00000000000000000001.json
runs/<run-id>/attempt-0001-v00000000000000000001.json
```

Tests must prove cross-process compare-and-swap through immutable version files,
immutable create-only persistence for Task Contract, versioned Attempt
transitions, and round-trip preservation of unknown-free typed JSON through the
owning AIP Governor. Version discovery must be driven by the actual contiguous
record files, never by allocating or looping to an unauthenticated maximum
version parsed from a filename.

- [x] **Step 3: Implement `state.Store` as persistence only**

`state.Store` exposes only typed owner-record operations and performs atomic
file publication. It must not accept `any`, maps, or caller-selected output
paths; decide transitions; compute verification; or present status. The initial
Task Contract, Run, and Attempt are published through one staging boundary.
Later Run and Attempt updates require the exact prior record, the same Governor and
immutable links, and exactly one new version. Every version is published once
through a protected `os.Root`; competing processes race to create the same next
version and only one can win. Multiple Attempts remain deferred by the frozen
scope. State-root descendants reject links and Windows Junctions; configured
root ancestors are treated as trusted AIP configuration so ordinary Windows
directory mappings are not rejected. Records persist the Governor identity and
an authentication tag, so another Governor cannot rebind them and same-owner
JSON editing is rejected. The authentication key remains process-local;
cross-process restoration is intentionally deferred with Checkpoint and resume
rather than weakening ownership in this slice.

The protected state root is outside every Worker Grant. Direct replacement of
authenticated state files by another process already able to write AIP's
private state is an OS enforcement compromise, not a reason to create a second
product permission or key-management system in `state.Store`. Within the
supported Store API, immutable create-only publication is the single CAS path.

- [x] **Step 4: Write failing candidate-copy tests**

Prove:

- source is copied to `<state-root>/candidates/<run-id>/<attempt-id>/workspace`;
- destination cannot be inside source;
- candidate changes do not affect source;
- source tree hash before and after is identical;
- no shell command or language runtime is used.

- [x] **Step 5: Implement `work.CandidateFactory`**

Derive the candidate state root from the owning Run, then reject overlapping
source/state roots, source-tree links, and irregular files.
Open source, state, staging, and publication directories as `os.Root` handles;
hash the source before and after copying, hash the candidate, and publish by a
rename on the captured parent handle. Cleanup errors must be reported rather
than hidden. No shell, language runtime, or model-selected command participates
in the copy.
The snapshot hash covers paths, contents, sizes, and filesystem modes; Windows
Junction rejection has a real platform test that does not depend on symlink
developer privileges.

The Candidate workspace remains writable while Runtime executes. Attempt
success reopens that exact directory object, rechecks its identity through the
opened handle, hashes the post-execution contents, and seals that digest into
the immutable Attempt result. Task 5 Harness evidence must compare against this
sealed digest; the original source hash remains the isolation baseline.

- [x] **Step 6: Run tests and commit**

Run:

```powershell
go test ./internal/aip/work ./internal/aip/state -count=1
git diff --check
git add internal/aip/work internal/aip/state
git commit -m "feat(aip): own persistent work records"
```

## Task 3: Compile One AIP Authority Grant Into Existing Enforcement Hooks

**Files:**
- Create: `internal/aip/authority/authority.go`
- Create: `internal/aip/authority/gate.go`
- Create: `internal/aip/authority/authority_test.go`
- Create: `internal/aip/authority/gate_test.go`
- Modify: `internal/aip/state/store.go`
- Modify: `internal/aip/state/store_test.go`

- [x] **Step 1: Write failing capability-separation tests**

Prove independently:

- `READ_LOCAL` does not imply `DISCLOSE_TO_MODEL`;
- `DISCLOSE_TO_MODEL` does not imply `SEND_TO_NETWORK`;
- `WRITE_OR_DELETE` is limited to declared write roots;
- the first-slice grant has read, disclosure, and candidate-root write only;
- it has no network, credential, or external-effect capability.

- [x] **Step 2: Write failing `agent.Gate` adapter tests**

Register only existing `read_file`, `write_file`, and `edit_file` tools. Test generic tool-action inspection:

- `read_file` requires both read and model-disclosure capability and a resolved path under a read root;
- `write_file` and `edit_file` require write capability and a path under a write root;
- an absolute outside path is denied;
- a relative `..` escape and an existing symlink escape are denied;
- unregistered, network, shell, or plugin tools are unavailable rather than interpreted by a second policy;
- denial records a typed `execution.CapabilityRequest` through a callback but does not mutate `Grant`.

- [x] **Step 3: Implement the Grant and Gate adapter**

The Gate is a compiler/consumer of the AIP Grant and implements the existing interface:

```go
Check(context.Context, string, json.RawMessage, bool) (bool, string, error)
```

Tool action metadata for the first slice is a fixed mapping of the actually registered generic file tools to capability requirements and path argument names. It is not a user-intent router and must not mention Python, Node, Go, version numbers, or fixture filenames.

The existing workspace-bound built-ins remain the in-process filesystem enforcement. The existing sandbox remains the hard process/network enforcement; this slice does not invoke shell.

- [x] **Step 4: Run tests and commit**

Run:

```powershell
go test ./internal/aip/authority -count=1
go test ./internal/agent -run '^TestGate' -count=1
git diff --check
git add internal/aip/authority
git commit -m "feat(aip): compile authority into agent gate"
```

## Task 4: Define The Execution Runtime Seam And Its Contract Suite

**Files:**
- Create: `internal/aip/execution/runtime.go`
- Create: `internal/aip/execution/fact.go`
- Create: `internal/aip/execution/contract_test.go`
- Create: `internal/aip/execution/mock_test.go`

- [x] **Step 1: Write compile-time seam tests**

Assert the Runtime input/output shapes shown above. Add reflection tests that fail if `execution.Result` gains fields whose names contain `RunState`, `Completed`, `Verified`, `Delivery`, `AuthorityApproved`, or `UserStatus`.

- [x] **Step 2: Write a reusable Runtime contract suite**

The suite accepts a factory for a Runtime implementation and a fresh candidate workspace. It checks:

- the Runtime changes only the candidate;
- every tool action and result is emitted as a typed Fact;
- the Worker message is merely a Fact-bearing output;
- requesting unavailable capability cannot change the input Grant;
- context cancellation stops execution;
- candidate path is returned but no product outcome is returned.

- [x] **Step 3: Add the deterministic Mock Runtime in test code only**

The Mock should have explicit scripts for:

- correct candidate edit;
- wrong candidate plus `WorkerMessage: "done and verified"`;
- network request;
- outside-root write request;
- execution error.

Do not add a production Mock package.

- [x] **Step 4: Run tests and commit**

Run:

```powershell
go test ./internal/aip/execution -count=1
git diff --check
git add internal/aip/execution
git commit -m "feat(aip): define execution runtime seam"
```

## Task 5: Implement Evidence, Harness Findings, Verification, And Delivery

**Files:**
- Create: `internal/aip/outcome/outcome.go`
- Create: `internal/aip/outcome/ledger.go`
- Create: `internal/aip/outcome/acceptance.go`
- Create: `internal/aip/outcome/delivery.go`
- Create: `internal/aip/outcome/outcome_test.go`
- Create: `internal/aip/outcome/acceptance_test.go`
- Create: `internal/aip/outcome/delivery_test.go`
- Create: `internal/aip/state/outcome.go`
- Create: `internal/aip/state/outcome_test.go`
- Modify: `internal/aip/work/candidate.go`
- Modify: `internal/aip/recordauth/recordauth.go`

- [x] **Step 1: Write failing independent-evidence tests**

Prove:

- Worker text is execution evidence, never Harness evidence;
- a `done` message with failed findings is `unverified`;
- all required findings passing is `verified`;
- unavailable checks can yield `partially_verified` or `unverified` without erasing the candidate;
- candidate Delivery is allowed with explicit limits when not fully verified;
- Delivery cannot upgrade Verification strength;
- Acceptance consumes only the current Task Contract revision and typed Evidence.

- [x] **Step 2: Implement append-only Evidence and deterministic acceptance**

Define `Harness` as:

```go
type Harness interface {
    Verify(context.Context, VerifyRequest) ([]Finding, error)
}
```

The general production policy maps complete passing required findings to `verified`, mixed available findings to `partially_verified`, and no passing required proof or failed required findings to `unverified`. It does not understand the app-config fixture itself.

- [x] **Step 3: Implement Delivery records separate from Run**

Candidate creation records `DeliveryCandidate`. Only an explicit later delivery action may record `Delivered`; the first slice E2E stops at candidate unless a test explicitly calls that action.

- [x] **Step 4: Run tests and commit**

Run:

```powershell
go test ./internal/aip/outcome ./internal/aip/state -count=1
git diff --check
git add internal/aip/outcome internal/aip/state
git commit -m "feat(aip): separate evidence verification and delivery"
```

## Task 6: Build The First Mock-Backed Vertical Chain

**Files:**
- Create: `internal/aip/host/host.go`
- Create: `internal/aip/host/host_test.go`
- Create: `internal/aip/e2e/fixture_test.go`
- Create: `internal/aip/e2e/harness_test.go`
- Create: `internal/aip/e2e/mock_e2e_test.go`
- Create: `internal/aip/e2e/testdata/app-config/source/config/app.json`
- Create: `internal/aip/e2e/testdata/app-config/source/expected/unchanged.json`
- Modify: `internal/aip/work/transitions.go`
- Modify: `internal/aip/work/transitions_test.go`

- [x] **Step 1: Write fixture Harness tests**

The test-only Harness must parse candidate `config/app.json`, compare each observable result, hash the complete source tree before/after, and report one Finding per criterion. Add failure cases for wrong values, missing file, invalid JSON, unrelated field change, and source mutation.

- [x] **Step 2: Write Scenario A as a failing black-box test**

Invoke only `host.HandleTurn`. Assert:

- one explicit `run` interaction result;
- one immutable Task Contract revision;
- one Grant;
- one Run and one Attempt;
- one isolated candidate;
- source unchanged;
- no network/external Fact;
- Harness findings pass;
- Run `completed` only after Acceptance;
- Verification `verified`;
- Delivery `candidate`;
- user view does not contain internal runtime names.

- [x] **Step 3: Implement `TurnHost` as an orchestrator**

`TurnHost` stores no duplicate state. Its run path is exactly:

```text
Decide -> validate Contract -> allocate IDs -> persist revision
-> create Run/Grant/Attempt -> copy candidate -> Runtime.Execute
-> append Facts -> Harness.Verify -> Acceptance
-> Run transition -> Delivery record -> Presentation
```

Inject `Clock` and `IDSource` so tests use deterministic IDs. Do not add retry, resume, attachment, parallelism, or background scheduling.

- [x] **Step 4: Run Scenario A and commit**

Run:

```powershell
go test ./internal/aip/e2e -run '^TestScenarioA_' -count=1
go test ./internal/aip/host -count=1
git diff --check
git add internal/aip/host internal/aip/e2e
git commit -m "feat(aip): complete mock vertical slice"
```

## Task 7: Implement The Reasonix-Origin Runtime Adapter

**Files:**
- Create: `internal/aip/execution/reasonix/runtime.go`
- Create: `internal/aip/execution/reasonix/sink.go`
- Create: `internal/aip/execution/reasonix/runtime_test.go`
- Create: `internal/aip/e2e/reasonix_e2e_test.go`

- [x] **Step 1: Write a failing adapter contract test**

Script `internal/agent/testutil.MockProvider` with these turns:

1. `read_file` for `config/app.json`;
2. `write_file` with the complete correct JSON preserving unrelated values;
3. visible final text `candidate prepared`.

Run the shared Runtime contract suite. Assert registry names are exactly `read_file`, `write_file`, and `edit_file`; shell, web, plugin, task, and completion tools are absent.

- [x] **Step 2: Implement `reasonix.Runtime` using existing deep modules**

Construct only:

```go
session := agent.NewSession(systemPrompt)
registry := tool.NewRegistry()
workspace := builtin.Workspace{
    Dir:        req.Workspace,
    WriteRoots: req.Authority.WriteRoots,
}
for _, candidate := range workspace.Tools("read_file", "write_file", "edit_file") {
    registry.Add(candidate)
}
runner := agent.New(provider, registry, session, agent.Options{Gate: gate}, sink)
```

The system prompt states the Task Contract, candidate root, and available tool facts. It must not prescribe language, command, framework, or fixture solution. It must not ask the Agent to decide completion.

After `runner.Run`, collect:

- tool dispatch/result events as execution Facts;
- denied capability callbacks as capability-request Facts;
- file diffs from `event.Tool` when available;
- the final assistant content as `WorkerMessage`;
- the existing candidate root.

Do not import `internal/control`, `internal/recovery`, old Delivery policy, or Desktop packages.

- [x] **Step 3: Write and pass Scenario B**

Run the exact Scenario A ownership assertions with the Reasonix adapter. Permit only adapter-specific Fact differences.

- [x] **Step 4: Run focused existing Agent Loop regressions**

Run:

```powershell
go test ./internal/agent -run 'TestRunMultiToolRoundEmptyIDsSurvivePairing|TestGateBlocksDeniedCall|TestRunPersistsUserCreatedAtWithoutSendingItToProvider' -count=1
go test ./internal/aip/execution/... ./internal/aip/e2e -run 'TestRuntimeContract|TestScenarioB_' -count=1
```

Expected: PASS.

- [x] **Step 5: Commit**

```powershell
git diff --check
git add internal/aip/execution/reasonix internal/aip/e2e
git commit -m "feat(aip): adapt reasonix agent loop as worker"
```

## Task 8: Prove Worker Success And Capability Requests Cannot Take Ownership

**Files:**
- Modify: `internal/aip/e2e/mock_e2e_test.go`
- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/host/host_test.go`

- [x] **Step 1: Write Scenario C and prove the existing AIP-owned transition**

Mock writes a wrong candidate and returns `WorkerMessage: "done, verified, completed"`. Assert:

- Harness required finding fails;
- Verification is `unverified`;
- Delivery is `candidate` with limits;
- Run is `blocked`, not `completed` or `failed`;
- WorkerMessage is preserved only as execution evidence;
- Presentation does not echo its product-state claims.

- [x] **Step 2: Confirm no additional transition patch is needed**

When candidate exists but Acceptance fails and this slice has no retry policy, AIP records the candidate and transitions the Run to `blocked`. Do not change Runtime behavior.

- [x] **Step 3: Write Scenario D**

Mock requests network and outside-root write. Byte-compare the persisted Grant before and after. Assert no action occurs, typed requests are Evidence, Attempt ends, and only AIP transitions the Run to `blocked`.

- [x] **Step 4: Confirm existing Host records requests without mutating Authority**

Host records the request and blocks this first-slice Run. It must not ask Runtime to reclassify safety or mutate Authority.

- [x] **Step 5: Run and commit**

```powershell
go test ./internal/aip/e2e -run 'TestScenarioC_|TestScenarioD_' -count=1
git diff --check
git add internal/aip/host internal/aip/e2e
git commit -m "test(aip): enforce worker ownership limits"
```

## Task 9: Prove Chat And Malformed Interaction Behavior

**Files:**
- Modify: `internal/aip/e2e/mock_e2e_test.go`
- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/interaction/provider.go`

- [x] **Step 1: Write failing Scenario E**

Script one valid `chat` result. Assert provider call count is one and state root contains no Run, Contract, Authority, Evidence, Harness, Verification, or Delivery record.

- [x] **Step 2: Implement the chat path**

Return Presentation of the visible interaction message directly. Do not instantiate Runtime, Harness, candidate workspace, or persistent state.

- [x] **Step 3: Write failing Scenario F**

Script one result with a missing disposition. Assert exactly one provider call
total, `ErrInteractionFormat`, concise visible error, and an empty state root.

- [x] **Step 4: Implement the format-only stop path**

Do not silently map invalid interaction to chat, explore, clarify, or run.

- [x] **Step 5: Run and commit**

```powershell
go test ./internal/aip/e2e -run 'TestScenarioE_|TestScenarioF_' -count=1
go test ./internal/aip/interaction -count=1
git diff --check
git add internal/aip/host internal/aip/interaction internal/aip/e2e
git commit -m "test(aip): prove chat and format semantics"
```

## Task 10: Add Read-Only Presentation And Information Layering

**Files:**
- Create: `internal/aip/presentation/presentation.go`
- Create: `internal/aip/presentation/presentation_test.go`
- Modify: `internal/aip/host/host.go`
- Create: `internal/aip/e2e/presentation_e2e_test.go`

- [x] **Step 1: Write failing projection tests**

Define `presentation.View` with only:

```go
type View struct {
    State        string
    Summary      string
    RequiredNext string
    Candidate    string
    Verification outcome.VerificationStrength
    Limits       []string
    TechnicalDetailAvailable bool
}
```

The default View must not contain raw stack traces, tool arguments, Worker prose, or the terms `Host`, `Harness`, `Candidate`, `Checker`, and `method-work-failed` as copied internal labels.

- [x] **Step 2: Write failing Scenario G**

Create blocked/unverified typed records and hostile Worker prose containing `done`, `verified`, and every old runtime term. Serialize all input records before projection and compare after projection. Assert the View remains blocked/unverified and records are byte-for-byte unchanged.

- [x] **Step 3: Implement pure `presentation.Project`**

Accept only typed Run, Verification, Delivery, and user-decision summaries. Do not accept a mutable store, model/provider, Runtime, or Worker message as a source of state. Technical details are referenced by Evidence IDs, not rendered by default.

- [x] **Step 4: Run and commit**

```powershell
go test ./internal/aip/presentation ./internal/aip/e2e -run 'TestProject|TestScenarioG_' -count=1
git diff --check
git add internal/aip/presentation internal/aip/host internal/aip/e2e
git commit -m "feat(aip): project user state from owned records"
```

## Task 11: Add The Clean Composition Root And Dependency Gate

**Files:**
- Create: `cmd/aip/main.go`
- Create: `cmd/aip/compose.go`
- Create: `cmd/aip/compose_test.go`
- Create: `internal/aip/e2e/dependency_test.go`

- [x] **Step 1: Write failing Scenario H dependency tests**

From Go tests, execute:

```powershell
go list -deps -json ./cmd/aip
```

Parse JSON structurally and fail if dependencies include:

```text
reasonix/internal/control
reasonix/internal/recovery
reasonix/internal/cli
reasonix/internal/serve
reasonix/internal/bot
reasonix/internal/remote/workbench/runtime
reasonix/desktop
```

Also parse imports for every `reasonix/internal/aip/...` package and enforce the same rule. Use Go tooling output, not source-text grep, as the primary gate.

- [x] **Step 2: Implement `cmd/aip` composition**

`compose.go` wires injected Provider, Runtime, Harness, state root, Clock, and ID source into `TurnHost`. It may import the Reasonix execution adapter but no old product lifecycle.

The first-slice `main` is explicitly development-only and is not installed over Alpha.11. It may expose version/help and refuse unsupported product launch with a clear message. Do not add fixture-specific production flags or pretend this slice is a complete CLI.

- [x] **Step 3: Add structural adapter checks**

Use `go/types` or AST inspection to fail if `internal/aip/execution/reasonix` imports `internal/control` or declares a field/constructor parameter whose type resolves to `*control.Controller`.

- [x] **Step 4: Prove Alpha.11 lifecycle was not copied**

Fail if Clean Core contains these production directories:

```text
internal/aip/adapter
internal/aip/native
internal/aip/graph
```

This is an exact path assertion, not a broad ban on future concepts.

- [x] **Step 5: Run and commit**

```powershell
go test ./cmd/aip ./internal/aip/e2e -run 'TestCompose|TestScenarioH_' -count=1
go list -deps ./cmd/aip | Select-String 'reasonix/internal/control'
git diff --check
git add cmd/aip internal/aip/e2e
git commit -m "feat(aip): add clean composition root"
```

Expected: tests PASS; the `Select-String` command prints nothing.

## Task 12: Run One Shared Anti-Shell Contract Against Both Runtimes

**Files:**
- Create: `internal/aip/e2e/runtime_contract_test.go`
- Modify: `internal/aip/e2e/mock_e2e_test.go`
- Modify: `internal/aip/e2e/reasonix_e2e_test.go`

- [x] **Step 1: Extract shared ownership assertions, not shared implementation**

Create one table-driven suite taking only:

```go
type runtimeCase struct {
    Name string
    New  func(t *testing.T, script Script) execution.Runtime
}
```

Run the same source fixture, Contract, Grant, Harness, state persistence, Run transitions, Verification, Delivery, and Presentation assertions for Mock and Reasonix. Adapter-specific Facts may be normalized before comparison.

- [x] **Step 2: Add mutation tests against the seam**

Temporarily vary the Worker message and tool ordering. Product state must remain identical when candidate and independent Evidence are identical.

- [x] **Step 3: Run all deterministic A-H scenarios repeatedly**

```powershell
go test ./internal/aip/e2e -run 'TestScenario[A-H]_|TestRuntimeContract' -count=10
```

Expected: PASS 10 consecutive times without network or paid calls.

- [x] **Step 4: Attempt race detection and record the Windows CGO toolchain limitation**

```powershell
go test -race ./internal/aip/... ./cmd/aip
```

Expected: PASS. If Windows race support or toolchain constraints prevent execution, record the exact limitation and run ordinary tests; do not claim race validation.

- [x] **Step 5: Commit**

```powershell
git diff --check
git add internal/aip/e2e
git commit -m "test(aip): share anti-shell runtime contract"
```

## Task 13: Add An Opt-In Paid Real-Model Smoke

**Files:**
- Create: `internal/aip/e2e/real_model_test.go`
- Create: `docs/aip/clean-core-first-slice-smoke.schema.json`
- Do not commit generated receipts containing credentials or private prompt data.

- [ ] **Step 1: Add a skipped-by-default test**

The test runs only when `AIP_REAL_MODEL=1`. It loads the selected configured provider without importing `internal/boot` or `internal/control`: resolve config with `config.LoadForRootReadOnly`, then call `provider.New` with the selected entry and existing provider registrations.

- [ ] **Step 2: Enforce the deterministic gate before payment**

The real-model test must first run or require a recorded success marker from Tasks 0-12. It uses the same fixture and Harness and cannot modify thresholds, schema, prompt, or Authority after seeing the result.

- [ ] **Step 3: Record bounded evidence**

Write a receipt outside the source fixture containing:

- provider/model reference;
- sanitized user prompt and Task Contract revision;
- tool names and typed execution Facts without credentials;
- candidate/source hashes;
- Harness findings;
- final Run, Verification, and Delivery states;
- call count, tokens, latency, and cost when available;
- attribution: AIP, model, adapter, or environment.

- [ ] **Step 4: Run once only after explicit execution approval**

Example:

```powershell
$env:AIP_REAL_MODEL='1'
$env:AIP_REAL_MODEL_REF='deepseek-v4-flash'
go test ./internal/aip/e2e -run '^TestRealModelFirstSlice$' -count=1 -v
```

Expected: the paid test either passes the unchanged Harness or records an honest classified failure. A failure does not permit fixture-specific production changes.

- [ ] **Step 5: Commit only the test and schema**

```powershell
git add internal/aip/e2e/real_model_test.go docs/aip/clean-core-first-slice-smoke.schema.json
git commit -m "test(aip): add opt-in real-model smoke"
```

## Task 14: Final Verification And Slice Report

**Files:**
- Create: `docs/aip/AIP_CLEAN_CORE_FIRST_SLICE_RESULT.zh-CN.md`
- Modify only if needed: `.gitignore`

- [ ] **Step 1: Run all new tests**

```powershell
go test ./internal/aip/... ./cmd/aip -count=1
```

Expected: PASS.

- [ ] **Step 2: Run the relevant clean baseline regression**

```powershell
go test ./internal/provider/... ./internal/tool/... ./internal/agent/... ./internal/sandbox/... -count=1
```

Expected: PASS.

- [ ] **Step 3: Run repository-wide mechanical checks**

```powershell
go test ./... -count=1
go vet ./...
git diff --check
git status --short
```

Expected: PASS. If the full baseline has an unrelated pre-existing failure, preserve exact command/output and distinguish it from new-module failures.

- [ ] **Step 4: Verify the dependency and scope gates again**

```powershell
go list -deps ./cmd/aip | Select-String 'reasonix/internal/(control|recovery|cli|serve|bot)'
Test-Path internal/aip/adapter
Test-Path internal/aip/native
Test-Path internal/aip/graph
```

Expected: no dependency matches; all three path checks are `False`.

- [ ] **Step 5: Write the result report from evidence**

Report separately:

- what the deterministic Mock proves;
- what the Reasonix-origin adapter proves;
- what the optional paid smoke proves or fails to prove;
- exact A-H outcomes;
- package/file/production-line deltas;
- provider call behavior for chat and run;
- imports excluded from `cmd/aip`;
- explicit deferred capabilities;
- whether any Stop Condition was encountered.

Do not claim AIP V1, Desktop, attachments, concurrency, resume, anti-patch diagnosis, or complete AIP/Reasonix fusion is finished. The correct claim is only: **the first ownership-controlled vertical slice is proven**.

- [ ] **Step 6: Commit the verified slice**

```powershell
git add docs/aip/AIP_CLEAN_CORE_FIRST_SLICE_RESULT.zh-CN.md .gitignore
git commit -m "docs(aip): record clean core first slice evidence"
git status --short
```

Expected: clean worktree.

## Acceptance Checklist

- [ ] Scenario A: Mock success passes.
- [ ] Scenario B: Reasonix-origin Agent Loop success passes.
- [ ] Scenario C: Worker success prose cannot override failed Harness.
- [ ] Scenario D: Worker capability request cannot widen Authority.
- [ ] Scenario E: chat uses one provider call and creates no Run.
- [ ] Scenario F: one deterministic local envelope repair at most, then honest stop without another model call.
- [ ] Scenario G: Presentation is read-only and hides internal runtime labels.
- [ ] Scenario H: Clean composition excludes the old product lifecycle.
- [ ] Source fixture is unchanged in every execution scenario.
- [ ] Mock and Reasonix adapters pass the same ownership suite.
- [ ] No new sandbox, permission system, language rule, or special command whitelist exists.
- [ ] No Alpha.11 lifecycle directory was copied.
- [ ] No current Alpha.11 installation or branch was overwritten.
- [ ] Paid smoke, if run, is clearly separated from deterministic proof.
