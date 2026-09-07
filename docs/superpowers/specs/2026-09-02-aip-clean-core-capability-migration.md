# AIP Capability Recomposition Ledger

**Status:** Active architecture ledger; direct execution owner transferred,
repository-wide green gate still open

**Purpose:** Track each capability from mature source implementation to one AIP
production owner, including the old product responsibility that must leave the
shipped hot path.

## 1. Ledger Rule

Rows close by owner transfer, behavior proof, and old-owner exit. Copying code,
adding an adapter, or changing a package name does not close a row.

Each implementation change must declare:

```text
replaces: <old production responsibility and caller>
new owner: <AIP module>
retained implementation: <source capability, if any>
exit proof: <dependency, deletion, and behavior tests>
```

No row may remain closed while two production owners are reachable.

## 2. Recomposition Ledger

| Capability | Mature source implementation | Target AIP production owner | Recomposition action | Old owner that must exit |
|---|---|---|---|---|
| User interaction | Desktop, CLI, and ACP input plumbing | AIP Interaction | Keep transport mechanics; create one AIP Interaction Turn per top-level input | Legacy top-level routing and direct Agent entry |
| User task meaning | Existing conversation and Alpha.11 understanding work | AIP Task Contract | Retain visible context; compile user-confirmable meaning without implementation choices | Worker prompt or legacy session as task authority |
| Run and Attempt | Alpha.11 GraphRunner concepts and Clean Core records | AIP Run governance | Preserve durable IDs and independent lifecycle axes | Legacy task/session stop and ready state |
| Checkpoint and resume | Existing session/checkpoint persistence | AIP Run governance | Persist AIP state plus implementation payload; resume the same Run under current Authority | Chat-only resume and worker-owned restart |
| Authority and risk | Existing approvals plus Alpha.11 authority evidence | AIP Authority | Compile one product grant; derive mechanical risk facts | Legacy approval/evidence gates as product policy |
| Model access | Baseline provider implementations | AIP Execution Engine Model Port | Reuse provider calls and streaming beneath authorized execution | Provider/runtime deciding task outcome |
| Context mechanics | Baseline session and context implementations | AIP Execution Engine Context Port | Reuse token/context mechanics without making session state authoritative | Legacy session as product lifecycle owner |
| Low-level Agent Loop | Baseline Agent Loop | AIP Execution Engine Agent Loop Core | Reuse the loop as bounded execution under Run and Authority | Agent Loop terminating Run or declaring completion |
| Tool protocol and registry | Baseline tools and registry | AIP Execution Engine Tool Registry | Reuse protocol and dispatch; emit proposed actions and execution facts | Tool registry generating product permission meaning |
| File tools | Baseline read/write/edit implementations | AIP Execution Engine file capabilities | Consume explicit read/disclose/write grants; report changes | Fixed evidence-path gate and hidden language/task policy |
| Terminal | Baseline terminal implementation | AIP Execution Engine terminal capability | Retain process execution and output capture; consume Authority and Sandbox spec | Terminal product mode or command policy owner |
| Git | Baseline Git implementation | AIP Execution Engine Git capability | Retain Git mechanics; expose blast radius and external effects | Git action self-approval or delivery authority |
| MCP and plugins | Baseline MCP/plugin implementations | AIP Execution Engine extension capabilities | Retain discovery and invocation; route effects through Authority and Evidence | Plugin subsystem widening permissions or task state |
| Sandbox | Existing Seatbelt, bubblewrap, and Windows enforcement | Sandbox Enforcer consumed by AIP | Keep hard enforcement; compile from one AIP Authority | Sandbox configuration presented as a second product policy |
| Workspace isolation | Clean Core candidate/workspace implementation | AIP Workspace / Candidate | Preserve source, isolate candidate, prevent path escape | Legacy session workspace as Run owner |
| Evidence | Clean Core Evidence Ledger plus mature event outputs | AIP Evidence registry | Normalize sourced facts and hashes; reject narration as evidence | Worker narrative as proof |
| Harness and Checker | Alpha.11 and Clean Core verification implementations | Independent Harness / Checker | Verify real entry points and return findings only | Worker self-verification or verifier deciding delivery |
| Acceptance | Clean Core acceptance policy | AIP Acceptance | Convert contract plus findings into evidence-bounded acceptance | Worker `done`, legacy `ready`, or test exit alone |
| Delivery | Clean Core delivery records | AIP Delivery | Allow candidate or delivered state independent of verification strength | Legacy completion response deciding delivery |
| Presentation | Existing UI rendering plus Clean Core projection | AIP Presentation | Render concise user facts; place diagnostics behind technical detail | Raw Host/Harness/Candidate/Checker state in chat |
| Failure diagnosis | Alpha.11 anti-patch design and evidence | AIP Run diagnosis policy | After repeated similar failures, diagnose from isolated facts before another write | Same-context self-justification and blind retry |
| Artifact input | Existing attachment storage and document capabilities | AIP Interaction / Authority / Execution Engine | Register explicit inputs; separate local read from model disclosure and network send | Hidden approved-evidence path overriding user input |
| Parallel Runs | Existing asynchronous execution primitives | AIP Run scheduler | Run independent work concurrently; isolate or serialize conflicting workspace writes | Global conversation or Controller execution lock |
| Desktop, CLI, ACP | Existing product shells | AIP product entries | Keep transport/UI infrastructure; remove direct legacy lifecycle calls | Legacy product entry and fallback paths |
| Product identity | Existing build and packaging machinery | AIP release composition | Rename after ownership exit; retain lawful provenance | Legacy visible product identity and updater lifecycle |

## 3. Current State

The first vertical slice closes only the initial ownership-proof portion of the
following rows:

- Interaction disposition.
- Task Contract persistence.
- Run and Authority record creation.
- Candidate isolation.
- Evidence, Verification, Acceptance, Delivery, and Presentation projection for
  the deterministic fixture.

Those proofs remain useful and must be retained.

On 2026-09-04, the direct file-execution composition was transferred to the
concrete AIP `execution.Engine`. The whole `execution.Runtime` seam,
`host.Dependencies.Runtime`, and `internal/aip/execution/reasonix` were deleted.
Provider-level scripts now drive the retained Session, low-level Agent Loop,
registry, Authority Gate, and file tools through the same Engine used by the
production composition root.

The owner transfer and AIP-specific gates pass, but this ledger does not mark
the overall migration stage unconditionally closed because `go test ./...`
still has pre-existing CLI and Windows/OpenSSH environment failures. Evidence
and exact attribution are recorded in
`docs/aip/AIP_CAPABILITY_RECOMPOSITION_STAGE1_RESULT.zh-CN.md`. Terminal, Git,
MCP/plugins, artifacts, concurrency, product shells, and identity remain open.

On 2026-09-04, the execution-failure and same-Run continuation substep was
transferred. Provider/loop errors now become AIP execution facts; Work Governor
finishes only the current Attempt and blocks the Run. A structured continuation
passes through the same `TurnHost.HandleTurn`, restores the authenticated Task
Contract and Authority, appends Attempt N+1 to the same Run, and copies the
failed candidate into a distinct continuation workspace. It does not rerun the
Interaction Decider or create Acceptance/Delivery for the failed Attempt.

This does not close the Checkpoint/resume or Failure diagnosis rows. Startup
crash conversion, Checkpoint payload restoration, cancellation semantics,
repeated-failure diagnosis, shipped UI continuation, and parallel Runs remain
open. Terminal composition was also deferred under the Stop Conditions because
the retained Windows Bash path is not wrapped by the existing sandbox; wiring
it now would either overstate enforcement or restore the legacy permission
owner. Exact evidence and code delta are recorded in
`docs/aip/AIP_ATTEMPT_CONTINUITY_STAGE_RESULT.zh-CN.md`.

Subsequent bounded transfers completed fact-isolated repeated-failure
diagnosis, authenticated cross-process recovery, and atomic terminal outcome
publication. Their exact boundaries remain in the corresponding stage-result
documents; they did not migrate product shells, Terminal, artifacts, or the
parallel Run scheduler.

On 2026-09-04, Authority ingress stopped inferring the source workspace as the
only permitted input. Every new persistent Run now requires one explicit
product-supplied `authority.Scope`; the Authority Governor binds it to the Run
and isolated Candidate, and continuation restores the authenticated persisted
Grant instead of replacing it. The old `NewFirstSliceGrant` path was deleted.
An E2E Run can consume an explicitly listed external input root, while a Run
without Scope stops before Candidate or state publication. This closes the
implicit workspace-only Authority substep, not the Authority-mode UI,
artifact registration, document parsing, or Terminal rows. Evidence is in
`docs/aip/AIP_EXPLICIT_AUTHORITY_INGRESS_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the Artifact input ownership substep replaced that temporary
broad-root proof with exact, authenticated task inputs. The product entry now
supplies `InputSpec` values; Work resolves and hashes each regular file into the
Task Contract, while Authority independently grants exact local-read and model-
disclosure paths. Execution can consume a listed external file without gaining
access to its siblings. A missing input grant stops before Run/Candidate
publication, and changed bytes stop continuation before another Attempt. No
format parser, evidence directory, language rule, or second permission object
was introduced. This closes the Clean Core Artifact identity/Authority substep,
not document understanding or shipped Desktop/CLI/ACP attachment wiring.
Evidence is in `docs/aip/AIP_ARTIFACT_INPUT_OWNERSHIP_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the Artifact materialization substep made those authenticated
inputs directly usable by the AIP Execution Engine. One generic
`inspect_artifact` capability now provides bounded local text, DOCX, text-layer
PDF, and structural image materialization under the same exact read/disclosure
Grant. The old Control package's PDF process implementation was deleted and its
legacy reference renderer delegates to the AIP capability. Execution fact
projection now uses the Tool protocol's `ReadOnly` fact instead of a
`read_file` name exception. No OCR, cloud conversion, new dependency, second
permission object, model pre-call, or product entry wiring was added. Evidence
and retained limits are in
`docs/aip/AIP_ARTIFACT_MATERIALIZATION_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the Parallel Run governance substep proved that two independent
Clean Core Runs enter the real Execution Engine concurrently and that Runs
starting from one source write only their distinct Candidate snapshots. The
initial plan proposed a per-Run memory lock, but the failing tests showed that
State's authenticated compare-before-publish transition already admits only
one continuation successor; that duplicate lock was therefore not added. The
only production defect was concurrent access to injected Host ID/Clock
resources, now covered by a short Host-owned critical section that never spans
model, tool, Candidate, or Harness work. This closes the Clean Core concurrency
proof, not the shipped Desktop row: old product entries still need migration
before installed conversations can run in parallel. Evidence is in
`docs/aip/AIP_PARALLEL_RUN_GOVERNANCE_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the independent outcome-axes substep removed Host's shortcut
that treated every non-verified Acceptance as a blocked Run. Outcome now
authenticates whether required verification actually failed. A succeeded
Attempt whose checks are unavailable can complete its Run while retaining
`partially_verified` or `unverified` strength and a limited candidate Delivery;
an explicit required failure still blocks the Run even when Worker prose claims
completion. No lifecycle state, verifier, model call, or product-entry path was
added. Evidence is in
`docs/aip/AIP_INDEPENDENT_OUTCOME_AXES_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the parent-conversation continuity substep replaced stateless
Interaction requests that contained only the system contract and current user
input. One `ProviderDecider` now owns one AIP parent conversation and admits
only successfully decoded and semantically validated AIP turn records into its
context. Clarification contracts therefore remain available when the user
answers or corrects the next turn, while rejected turns leave no context
residue. Admission is serialized only within that conversation; separate
deciders remain isolated and independently runnable. The retained
`agent.Session` is used only for thread-safe message storage mechanics and does
not own Run, Authority, Acceptance, or Delivery. This adds no model call and
does not restore the legacy Controller. It closes in-process AIP Interaction
continuity only: product-shell wiring and cross-process conversation
persistence remain open. Evidence is in
`docs/aip/AIP_CONVERSATION_CONTINUITY_STAGE_RESULT.zh-CN.md`.

On 2026-09-04, the foreground Terminal capability was recomposed directly into
the AIP Execution Engine. The existing AIP Grant now distinguishes local
process execution from explicit unconfined host execution. On hosts with the
retained sandbox backend, its actual write roots and network policy are passed
to that backend; when the backend is unavailable, AIP either holds the explicit
unconfined capability or denies the process. The legacy permission gate and
sandbox-escape approver are not imported or called. Process evidence is emitted
only after Authority allows execution and truthfully reports `sandbox` or
`host`; persisted facts are credential-redacted without changing the command
seen by the execution capability. No command, language, runtime, or version
policy was introduced. This closes the Clean Core foreground Terminal owner
transfer only. Background jobs and shipped Desktop/CLI/ACP policy mapping
remain open. Evidence is in
`docs/aip/AIP_TERMINAL_CAPABILITY_RECOMPOSITION_STAGE_RESULT.zh-CN.md`.

The product-entry pre-cutover audit at baseline `974c9daa8` found that direct
Shell wiring would still create a dual lifecycle: all shipped entries own a
complete legacy `control.SessionAPI`, while Clean Core does not yet close
read-only Explore/Clarify, Authority-profile compilation, production Provider
and Harness composition, event projection, or control actions. These are
ordered migration blockers, not reasons to add a Controller wrapper. The exact
call-path inventory and prohibited shortcuts are recorded in
`docs/aip/AIP_PRODUCT_ENTRY_CUTOVER_AUDIT.zh-CN.md`.

On 2026-09-05, the local Interaction closure in
`docs/superpowers/plans/2026-09-05-aip-non-run-interaction.md` was implemented.
Host now accepts Chat, Explore, Clarify, and Run; the Decider receives a typed
Turn request and may use the existing read, listing, and artifact capabilities
under an ephemeral Grant from the same Authority Governor. Input paths are
authorized before content registration, and disclosure remains independent.
A bounded `RunProtocol` replaced both AIP calls to the complete legacy Agent
product loop and the old private one-shot Interaction completion path. It owns
only provider/tool mechanics. The persistent Run wire format remains
compatible and no new Agent, Sandbox, permission framework, or persistent
state machine was introduced. Deterministic local evidence is recorded in
`docs/aip/AIP_LOCAL_INTERACTION_STAGE_RESULT.zh-CN.md`. Installed product
entries, Desktop/CLI/ACP cutover, cross-process conversation persistence, and
real-model behavior remain unverified or unmigrated.

## 4. Retained First-Slice Assets

The next transfer keeps:

- Task Contract, Run, Authority, Candidate, Evidence, Acceptance, Delivery, and
  Presentation ownership tests.
- Source/candidate isolation and source-hash proof.
- Deterministic scripted-provider behavior.
- The real low-level Agent Loop and file-edit path test.
- Paid real-model smoke evidence as an implementation confidence check.
- Worker-done versus independent-verification adversarial tests.

It does not keep the whole-runtime adapter as an architectural boundary.

## 5. First Transfer To Plan

The first implementation plan after approval must be limited to direct
Execution Engine formation:

1. Inventory every import, construction step, state mutation, and decision in
   `internal/aip/execution/reasonix`.
2. Classify each item as model, context, loop, tool protocol, registry, file
   capability, enforcement, or forbidden product decision.
3. Define only the lower AIP-owned capability seams required by the existing
   deterministic fixture.
4. Reuse provider, session/context mechanics, low-level loop, registry, and the
   existing read/write/edit file implementations directly in AIP composition.
5. Move mocks from the whole Runtime boundary to the lowest seam that varies in
   the test.
6. Transfer the shipped Clean Core caller to the direct Execution Engine.
7. Run the existing A-H ownership and behavior gates unchanged.
8. Add dependency and mutation proofs that no complete legacy Controller or
   Runtime is constructed and no execution fact can become a product decision.
9. Delete `internal/aip/execution/reasonix` in the completed transfer.
10. Record production lines added and deleted, default model-call change, old
    path removed, and authoritative-owner count.

The plan must not include terminal, Git, MCP/plugins, document extraction,
parallel scheduling, UI migration, or product renaming. Those are later ledger
rows and begin only after this owner transfer is complete.

## 6. Exit Proofs

A ledger row requires all applicable evidence:

- **Caller proof:** shipped entries call only the AIP owner.
- **Dependency proof:** production imports cannot reach the old Controller,
  Runtime, or product-policy package for that decision.
- **Mutation proof:** attempts by retained implementations to set higher-level
  facts are ignored or rejected.
- **Behavior proof:** retained mature capability still performs its intended
  work.
- **Deletion proof:** obsolete production branch, adapter, fallback, or gate is
  removed.
- **Replacement declaration:** the new abstraction names the old responsibility
  it replaced.
- **Negative proof:** replacing a retained implementation with a low-level mock
  does not erase AIP Task, Run, Authority, Evidence, Acceptance, Delivery, or
  Presentation semantics.

## 7. Permanent Exclusions

This recomposition does not:

- add or replace a sandbox;
- add a third permission system;
- establish language- or runtime-version policy for generic work;
- restore fixed evidence paths as user-intent policy;
- copy the Alpha.11 product architecture into Clean Core;
- retain a complete Reasonix Runtime behind an adapter;
- broadly rewrite mature provider, context, loop, terminal, Git, MCP, plugin, or
  sandbox implementations;
- use product renaming as ownership evidence;
- claim completion from test count alone.

## 8. Ledger Completion

The ledger is complete only when every row has one reachable production owner,
the old product owner has exited the shipped hot path, all anti-shell E2E tests
pass, and the final dependency graph contains AIP plus decomposed capabilities,
not AIP wrapped around another product.
