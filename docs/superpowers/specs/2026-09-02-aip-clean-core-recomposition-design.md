# AIP Clean Core Recomposition Design

**Status:** Written design awaiting user review

**Date:** 2026-09-02

**Clean baseline:** Reasonix v1.19.5 at `34af76be31668b40a710e98e44c50a82ab9ff333`

**Alpha.11 evidence source:** `ca32ec0616bbb0e37e77e8217c9a62e604b7a049`
on `aip-v1-native-integration`

**Companion documents:**

- `CONTEXT.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-first-vertical-slice.md`

## 1. Decision

AIP will be recomposed from the clean Reasonix v1.19.5 baseline. Alpha.11 is a
frozen prototype and evidence source; its complete product lifecycle will not
become the base of the new implementation.

The migration route, state rule, and execution seam are one inseparable design:

1. **Migration route:** build an AIP Clean Core from the clean baseline.
2. **State rule:** each fact has one authoritative owner.
3. **Execution seam:** AIP uses Reasonix-origin execution through a narrow
   Execution Runtime interface.

Doing only one or two of these is not acceptable. A Clean Core outside the
Alpha.11 lifecycle is another shell. A new state model inside Alpha.11 keeps the
old product lifecycle. A renamed adapter holding a complete Controller is still
the old composition.

## 2. Problem

Alpha.11 contains real AIP behavior, but important product decisions still pass
through the complete Reasonix Controller lifecycle:

- normal Run admission depends on the L1 parent model voluntarily calling the
  optional `aip_enter_task` tool;
- parent conversation execution still constructs Reasonix Controller,
  executor, session, checkpoint, hooks, guardian, and in-flight turn state;
- current ownership tests import `internal/control`, so passing them proves
  repaired behavior inside the old lifecycle rather than independence from it;
- Presentation can derive Run, Delivery, and Verification from an L1 report;
- Authority, resume, evidence, and UI projection have required repeated mapping
  between old and new representations.

The result is low locality: a change in user meaning, authority, or task state
touches many shallow modules and compatibility paths.

This design treats Word, PDF, Python, parallelism, and similar failures
carefully. Some were caused by ownership conflicts; others may be ordinary
parser, toolchain, process, or UI defects. Clean Core removes structural causes
but does not claim to eliminate every engineering bug.

## 3. Goals

- AIP owns every top-level Interaction Turn exactly once.
- Each turn ends with an explicit `chat`, `explore`, `clarify`, or `run`
  disposition. Silence or failure to call an optional tool cannot implicitly
  become chat.
- Ordinary chat uses the normal response model call and creates no persistent
  Run, Authority Grant, Harness, Checker, or extra default model call.
- Persistent work uses separate authoritative records for task meaning, Run,
  Authority, Evidence, Verification, and Delivery.
- Reasonix-origin implementation reports facts and proposed actions only.
- Presentation is a read-only projection.
- The same black-box ownership tests pass with both a Mock Execution Runtime and
  a Reasonix Execution Runtime.
- The AIP composition root does not depend on the Reasonix product Controller,
  Goal, Recovery, Delivery, or user-status policies.
- Mature provider, tool, terminal, plugin, MCP, sandbox, session, workspace, and
  low-level Agent Loop implementations are reused where their existing
  interfaces are sufficiently deep.

## 4. Non-Goals

The first implementation plan will not include:

- PDF, Word, image, or general attachment ingestion;
- parallel Runs or parallel writable work;
- crash recovery or full Checkpoint restoration;
- repeated-failure diagnosis and anti-patch routing;
- long-term memory, feedback learning, MoE, reinforcement learning, or
  personalization;
- automatic Skill or MCP acquisition;
- multi-agent orchestration;
- full Desktop migration, visual redesign, or branding cleanup;
- a new Sandbox, container runtime, or permission framework;
- a rewrite of provider, tool, terminal, plugin, MCP, sandbox, or low-level
  Agent Loop implementations.

These capabilities are classified in the migration companion. Deferral from the
first slice does not remove mandatory V1 behavior.

## 5. Architecture

```text
User
  |
  v
AIP Interaction module
  |-- chat ---------> read-only Presentation
  |-- explore ------> authorized read-only execution, then Presentation
  |-- clarify ------> one user decision, then a new Interaction Turn
  `-- run ----------> Task Contract Revision
                         |
                         v
                      Run module <---- Authority module
                         |
                         v
                 Execution Runtime seam
                         |
             +-----------+-----------+
             |                       |
             v                       v
       Mock adapter          Reasonix adapter
                                     |
                                     v
                         Reasonix-origin implementation
                         agent/provider/tool/sandbox/...
                                     |
                                     v
                              Execution Facts
                                     |
                                     v
                         Evidence and Acceptance module
                                     |
                                     v
                             Delivery record
                                     |
                                     v
                         read-only Presentation
                                     |
                                     v
                                   User
```

### 5.1 Interaction module

The Interaction module owns the top-level turn. The normal model response and
the machine-readable disposition are produced by the same provider turn; AIP
does not add a default classification call before ordinary conversation.

The provider-facing adapter must require one final interaction result. Providers
with structured output use a required schema. Tool-capable providers may use a
required internal final-response tool. A provider adapter that cannot guarantee
an explicit result returns an interaction-format error. One deterministic local
repair may remove a malformed transport wrapper such as a single JSON code
fence; it must not make a second model call. Semantic validation failures stop
honestly and are never relabelled as format repair. The adapter never silently
defaults to chat.

The disposition is an end-of-turn fact:

- `chat`: answer only; no persistent work.
- `explore`: the turn performed or requests authorized read-only investigation;
  no engineering write Authority exists.
- `clarify`: exactly one unresolved user decision is presented.
- `run`: the result includes a Task Contract draft suitable for persistent work.

This is semantic model judgment with mechanical completeness validation. It is
not a keyword router and does not classify users into fixed personas.

### 5.2 Task Contract module

A Task Contract Revision stores only user-meaningful facts:

- goal;
- observable result;
- constraints and prohibited outcomes;
- non-goals;
- authorization-relevant user choices;
- acceptance intent;
- unresolved decisions, which must be empty before execution begins.

Language, algorithm, framework, file paths, and commands remain model choices
unless the user or repository explicitly makes them requirements. A correction
creates a new immutable revision; no Run may execute an older revision after the
new revision becomes current.

### 5.3 Run module

The Run module owns persistent work identity and transitions. It links rather
than embeds the other records:

```text
RunRecord
  -> current TaskContractRevision ID
  -> current AuthorityGrant ID
  -> Attempt IDs
  -> Checkpoint IDs
  -> EvidenceLedger ID
  -> DeliveryRecord IDs
```

The Run module does not interpret model prose, command output, or UI text. It
accepts typed facts from the corresponding owners.

Run state remains independent from outcome strength:

```text
Run:          running | blocked | failed | cancelled | completed
Delivery:     none | candidate | delivered
Verification: verified | partially_verified | unverified
```

An Attempt failure is appended as an Execution Fact. A transition to Run
`failed` requires the Run policy to establish that no permitted continuation is
available or the user has chosen to stop.

### 5.4 Authority module

The Authority module compiles user settings and approved actions into one
Authority Grant. At minimum it distinguishes:

```text
READ_LOCAL
DISCLOSE_TO_MODEL
SEND_TO_NETWORK
USE_CREDENTIAL
WRITE_OR_DELETE
EXTERNAL_EFFECT
```

The Execution Runtime receives only the current grant. A capability request is
an Execution Fact; it cannot widen the grant. The Sandbox enforces the compiled
filesystem, process, and network constraints but does not create another user
permission interpretation.

Risk facts are mechanical: paths, object counts, version-control state,
reversibility, persistence, network destination, data disclosure, credentials,
resource use, and external effects. A model may translate these facts for the
user but cannot approve its own action.

### 5.5 Execution Runtime seam

The interface at this seam exposes authorized implementation work, not a second
product lifecycle.

Inputs are limited to:

- Run and Attempt identity;
- isolated workspace;
- current Task Contract Revision;
- current Authority Grant;
- available tool capabilities;
- public Evidence references;
- budget and stop signal.

Outputs are limited to:

- proposed tool actions;
- tool and command results;
- file changes and candidate artifacts;
- model candidate output;
- execution errors;
- capability requests.

The interface has no fields or events for `Run completed`, `Delivery delivered`,
`Verification verified`, `Authority approved`, or user-task satisfaction.

The Reasonix adapter must not hold or construct a complete
`internal/control.Controller`. It may depend on lower implementation modules
such as `internal/agent`, `internal/provider`, `internal/tool`,
`internal/sandbox`, `internal/plugin`, session mechanics, workspace mechanics,
and terminal execution.

### 5.6 Evidence, Acceptance, and Delivery

Execution Facts become Evidence only after the Evidence module records their
source and relation to a Run, Attempt, candidate, and Task Contract Revision.

Harness and Checker findings are independent Evidence. A Worker `done` message
is never independent verification.

Acceptance compares the current candidate and Evidence against the current Task
Contract Revision. It produces Verification strength and unmet conditions. AIP
may deliver a candidate with partial or missing verification, but the displayed
claim cannot exceed the Evidence.

Delivery records what was offered, its Verification strength, remaining limits,
and the user's response. It does not duplicate Run state.

### 5.7 Presentation module

Presentation reads authoritative records and translates them into concise user
language. It cannot parse L1 prose to infer state and cannot mutate or upgrade
Run, Authority, Verification, or Delivery.

Default Presentation contains only:

- current state;
- what happened;
- what the user must decide, if anything;
- what is available;
- verification strength and remaining limits.

Internal runtime names, raw receipts, stack traces, and full Evidence chains are
available only in technical detail or audit views.

## 6. Dependency Rules

The following rules are release-blocking and mechanically tested:

1. Core AIP packages do not import `internal/control`, Desktop packages,
   Reasonix Goal policy, Reasonix Recovery policy, Reasonix Delivery policy, or
   Reasonix user-status projection.
2. The Reasonix Execution Runtime adapter does not contain or receive a complete
   `*control.Controller`.
3. The AIP composition root is `cmd/aip`; `go list -deps ./cmd/aip` must not
   include the forbidden product-lifecycle packages.
4. Mock and Reasonix adapters run the same ownership E2E suite.
5. Presentation tests fail if Presentation infers or mutates authoritative
   state.
6. When a new production path takes ownership, the corresponding old authority
   path is absent from the AIP binary in the same change.
7. The clean branch does not copy Alpha.11 `internal/aip/adapter`,
   `internal/aip/native`, or `internal/control` modifications wholesale.

## 7. Data Flow

For the first persistent task:

1. AIP receives one Interaction Turn.
2. The Interaction module returns explicit `run` plus a Task Contract draft in
   the same model turn.
3. Mechanical validation confirms the draft has no unresolved decision.
4. AIP persists a Task Contract Revision.
5. The Run module creates a Run linked to that revision.
6. The Authority module creates the initial Authority Grant from user settings
   and task facts.
7. The Run module starts one Attempt and calls the Execution Runtime.
8. The adapter emits Execution Facts and a candidate artifact.
9. The Evidence module records the diff, candidate, and Harness findings.
10. Acceptance records Verification strength.
11. Delivery records the candidate and remaining limits.
12. Presentation renders only those records.

## 8. Error And Continuation Semantics

- Missing or malformed Interaction disposition: one deterministic local
  envelope repair is allowed, then an honest interaction error; no second model
  judgment and no silent chat fallback.
- Unresolved Task Contract decision: `clarify`; no Run execution.
- Worker execution error: Attempt records failure; Run remains `running` or
  becomes `blocked` according to typed continuation facts.
- Capability missing: Run becomes `blocked`; user or environment resolution
  updates Authority or prerequisites, then the same Run continues.
- Worker claims completion but Harness fails: Delivery may contain a candidate,
  Verification is `unverified`, and Run is not marked completed by the Worker.
- Harness unavailable: candidate delivery is allowed as `unverified` with the
  missing check named explicitly.
- Presentation failure: authoritative records remain unchanged; the UI may show
  a generic projection error and technical detail.

## 9. Testing Strategy

Testing proceeds from ownership outward:

1. Package tests for record invariants and state transitions.
2. Interface contract tests shared by Mock and Reasonix adapters.
3. Black-box ownership E2E through `cmd/aip` or an equivalent composition-root
   fixture.
4. Dependency tests proving forbidden imports and dependencies are absent.
5. Deterministic Agent Loop E2E with a scripted provider.
6. One paid real-model smoke only after deterministic tests pass; it measures
   model behavior and does not replace product ownership tests.

Alpha.11 tests are migrated by behavior. Tests that import `internal/control`
must be rewritten against the new composition root; copying them unchanged does
not satisfy Clean Core acceptance.

## 10. Delivery Sequence

The overall program is decomposed into independently reviewable sub-projects:

1. **First vertical slice:** explicit turn -> Task Contract -> Run/Authority ->
   one Attempt -> Harness/Evidence -> Delivery/Presentation, with two adapters.
2. **Authority and risk completion:** full profiles, external effects, and
   capability escalation.
3. **Continuity:** repeated Attempts, Checkpoints, crash recovery, and same-Run
   resume.
4. **Understanding and anti-patch behavior:** correction, isolated failure
   diagnosis, structural/local/non-code outcomes, and third-write governance.
5. **Artifact ingestion:** Word, PDF, images, local disclosure, and model
   capability adaptation.
6. **Concurrency:** independent Runs and conflicting workspace writes.
7. **Desktop composition:** AIP UI, technical detail, settings, and installation.
8. **Deferred V2 research:** memory, feedback learning, MoE, reinforcement
   learning, and advanced multi-agent behavior.

Each sub-project receives its own implementation plan. The first plan must not
include work from later sub-projects.

## 11. Completion Criteria

Clean Core recomposition is complete only when:

- every top-level input is owned by AIP and has an explicit disposition;
- ordinary chat remains lightweight and adds no default model call;
- Mock and Reasonix adapters preserve identical Run, Authority, Evidence,
  Verification, Delivery, and Presentation semantics;
- Reasonix-origin implementation cannot independently grant Authority,
  terminate a Run, declare completion, decide Delivery, or define user meaning;
- Presentation is read-only;
- the AIP binary excludes the old Reasonix product lifecycle;
- all migrated anti-shell E2E behaviors pass through the new composition root;
- deleting the AIP core would not leave a nearly complete user-facing Reasonix
  product under the `aip` executable.

Passing many unit tests or completing a refactor is not sufficient by itself.
