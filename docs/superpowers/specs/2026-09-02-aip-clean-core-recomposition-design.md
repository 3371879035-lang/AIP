# AIP Capability Recomposition Design

**Status:** Approved architecture, revised 2026-09-04; implementation plan
pending review of this written specification

**Scope:** Replace product modification and whole-runtime wrapping with
capability-by-capability recomposition into one AIP product.

## 1. Decision

AIP is the product, control plane, and only product lifecycle. Mature code from
the Reasonix baseline is a source of implementations, not a nested product,
runtime, Controller, policy owner, or user experience.

The target is not:

```text
AIP
  -> ExecutionAdapter
       -> Reasonix Controller or Reasonix Runtime
```

The target is:

```text
Human
  -> AIP Interaction
  -> Task Contract / Run
  -> Authority
  -> AIP Execution Engine
       -> model
       -> context
       -> low-level Agent Loop
       -> L2 deliberation capability
       -> tools
       -> terminal
       -> Git
       -> MCP / plugins
       -> sandbox enforcement
  -> Evidence
  -> Acceptance
  -> Delivery / Presentation
  -> Human
```

Many lower boxes may retain mature implementations whose source provenance is
Reasonix. The production graph contains no whole Reasonix product object and no
second product lifecycle.

## 2. Baselines And Evidence

- Clean implementation source baseline: `34af76be3166`.
- Alpha.11 behavior and ownership evidence source: `ca32ec061`.
- Completed first ownership-proof scaffold: `fd7e49e7d`.

The first slice proved AIP ownership of selected facts and exercised retained
provider, loop, and file-tool implementations. It did not prove final fusion.
Its `internal/aip/execution/reasonix` package is a temporary migration scaffold
and must be decomposed and removed from the production hot path.

Alpha.11 is an evidence and behavior source, not a tree to copy into Clean
Core. The clean baseline is the implementation source. Proven Alpha.11
principles and tests are migrated selectively.

## 3. Architecture Contract

### AIP owns

- User Interaction and user-facing meaning.
- Task Contract revisions.
- Run, Attempt, and Checkpoint governance.
- Authority and risk decisions.
- Task continuity, blocking, and resumption.
- Evidence registry and presentation.
- Acceptance policy.
- Delivery and user-facing result strength.

### AIP Execution Engine owns

- Composition of model, context, loop, tools, terminal, Git, MCP/plugins, and
  sandbox enforcement into authorized work.
- Conversion of an AIP execution request into proposed actions and execution
  facts.
- No product decision listed under AIP governance.

### Harness and Checker own

- Independent verification findings.
- The facts supporting `verified`, `partially_verified`, or `unverified`.
- No authority, delivery, or user-facing completion decision.

### Sandbox owns

- Hard filesystem, process, and network enforcement.
- Enforcement failures caused by operating-system or sandbox limits.
- No product permission meaning and no authority expansion.

### Retained source implementations may

- Execute model calls.
- Manage low-level context mechanics.
- Execute tools and terminal commands.
- Provide plugins, MCP, Git, and low-level Agent Loop behavior.
- Report facts, errors, and proposed actions.

### Retained source implementations may not

- Grant or widen Authority.
- Terminate an AIP Run.
- Equate one Attempt failure with Run failure.
- Declare AIP completion.
- Decide Acceptance or Delivery.
- Define user-facing task meaning.
- Serialize internal state directly as the default user response.

The governing test is:

> An execution capability may report facts and propose actions, but cannot
> adjudicate the whole task.

## 4. Stable Terms

### Production Owner

The sole AIP module authorized to decide one class of product fact. There is no
single giant manager: Interaction, Task Contract, Run, Authority, Evidence,
Acceptance, Delivery, and Presentation remain separate owners connected by
stable identifiers.

### Capability Recomposition

The migration unit is one capability. A mature implementation is connected to
its AIP owner at the narrowest useful boundary. A complete legacy Controller,
Runtime, product state machine, or UI lifecycle is never migrated as a unit.

### Source Provenance

Historical origin retained in Git history, licenses, open-source notices, and
useful comments. Source provenance does not imply runtime identity or decision
ownership.

### Production Hot Path

The dependency and call graph reachable from the shipped `aip` Desktop, CLI,
and ACP entries. Old source can remain temporarily for history, compatibility,
or migration tests. Its former production ownership has exited only when the
shipped hot path cannot call it to make that decision.

## 5. One Owner Per Product Fact

| Product fact | Sole production owner | Other components may do |
|---|---|---|
| User-visible task meaning | Interaction / Task Contract | Propose an interpretation |
| Run lifecycle | Run governance | Report execution facts |
| Attempt lifecycle | Run governance | Start or stop low-level work when instructed |
| Checkpoint continuity | Run governance | Persist implementation payloads |
| Read, disclose, network, write, or external authority | Authority | Request capability and consume the grant |
| Mechanical enforcement | Sandbox | Return enforcement facts |
| Candidate evidence | Evidence registry | Emit sourced observations |
| Verification finding | Harness / Checker | Supply artifacts and logs |
| Acceptance | Acceptance policy | Report findings |
| Delivery | Delivery | Offer candidate material |
| Default user output | Presentation | Supply facts and technical detail |

Two modules may store linked records. They may not independently decide the
same fact.

## 6. Execution Engine Shape

The final Execution Engine is AIP-owned composition, not an adapter around a
legacy runtime. Its lower capability seams are expected to cover:

```text
Execution Engine
  -> Model Port
  -> Context Port
  -> Agent Loop Core
  -> Tool Protocol and Registry
       -> file tools
       -> terminal
       -> Git
       -> MCP / plugins
  -> Sandbox Enforcer
  -> Execution Event Sink
```

The exact number of Go interfaces is an implementation decision. An interface
is justified only when it replaces a former production responsibility, enables
a real alternate implementation at that boundary, or prevents a lower
capability from claiming a higher product fact.

The Engine returns execution facts such as:

- proposed tool action;
- tool result;
- command exit and output;
- candidate file change;
- missing capability;
- enforcement failure;
- model or provider failure.

It never returns a product-level `completed`, `ready`, `delivered`, or authority
decision that AIP accepts without independent governance.

## 7. Migration Discipline

"Move and delete" means transfer the production owner, prove the new owner,
then remove the former owner from the production hot path. Physical source
deletion can follow later when compatibility and attribution permit it.

Every new abstraction or wiring change must include this review declaration:

```text
replaces: <old production responsibility and caller>
new owner: <AIP module>
retained implementation: <source capability, if any>
exit proof: <dependency, deletion, and behavior tests>
```

An abstraction is rejected when `replaces` is empty, when it only forwards to
the old owner, or when both old and new owners remain reachable in production.

Migration may span two or three commits:

1. Add a failing ownership or behavior test and the narrow target seam.
2. Transfer production callers and preserve behavior.
3. Delete or make unreachable the old owner, then prove exit.

The branch must not remain in a dual-owner state across a completed migration
stage.

## 8. Forbidden Shapes

- `AIP -> adapter -> complete Reasonix Controller or Runtime`.
- A pass-through wrapper that renames calls but preserves the old decision.
- Type aliases or compatibility facades that leave two production owners.
- Copying Alpha.11 package trees wholesale into a new `clean_core` layer.
- Treating package, module, command, or UI renaming as ownership migration.
- A new sandbox or a third permission framework.
- Language-, Python-version-, command-form-, or fixed-evidence-path policy in a
  generic task path.
- Expanding Authority because a worker says it needs more access.
- Combining Run, Delivery, and Verification into one `ready` or `failed` flag.
- Turning internal diagnostics into default chat output.

## 9. State Model

The following axes remain independent:

```text
Run:          running | blocked | failed | cancelled | completed
Delivery:     none | candidate | delivered
Verification: verified | partially_verified | unverified
```

An Attempt failure is evidence about one bounded effort. It does not terminate
the Run unless Run governance applies a terminal policy with supporting facts.

Incomplete verification does not forbid candidate delivery. It limits the
strength of the claim. The completion statement must never be stronger than
the evidence.

## 10. Authority And Risk

`READ_LOCAL`, `DISCLOSE_TO_MODEL`, and `SEND_TO_NETWORK` are distinct
capabilities. Reading a user-supplied Word or PDF locally does not implicitly
authorize disclosing its full contents to a remote model or sending it to a
different network service.

The execution model cannot approve its own action. AIP and the existing
enforcement substrate mechanically derive risk facts including:

- affected paths and object count;
- version-control or backup coverage;
- reversibility and persistence;
- workspace or system scope;
- network destination;
- data leaving the device;
- credential use;
- resource or monetary cost;
- external side effects.

The model may translate those facts into ordinary language. It cannot decide
that facts may be ignored or silently widen Authority.

## 11. Transfer Sequence

### Stage 0: Freeze the ownership scaffold

- Preserve the first-slice tests and paid-smoke evidence.
- Mark the whole-runtime adapter as transitional.
- Do not expand its responsibilities.

### Stage 1: Form the direct AIP Execution Engine

- Inventory every responsibility currently inside
  `internal/aip/execution/reasonix`.
- Define the smallest lower capability seams needed by the existing slice.
- Reuse the provider, session/context mechanics, low-level loop, registry, and
  three file tools directly under AIP composition.
- Move deterministic mocks to those lower seams.
- Transfer the production caller.
- Delete `internal/aip/execution/reasonix` after behavior and exit tests pass.

### Stage 2: Recompose terminal, sandbox, and Git

- Keep the mature hard-enforcement implementations.
- Remove any legacy product permission, stop, ready, or delivery interpretation
  from their production callers.
- Consume one AIP Authority decision.

### Stage 3: Recompose MCP and plugins

- Retain discovery and execution implementations.
- Make capability requests and effects observable to Authority and Evidence.
- Do not import a legacy product lifecycle.

### Stage 4: Recompose continuity and diagnosis

- Add Task Contract correction and prevent stale interpretations from running.
- Keep Attempt failure separate from Run termination.
- Require fact-isolated diagnosis before a third write after two similar
  failures.
- Continue the same Run through block and resume when policy permits.

### Stage 5: Recompose artifacts and concurrency

- Treat explicit Word, PDF, image, and other artifacts as AIP inputs.
- Compile local read and disclosure grants separately.
- Allow independent Runs to execute concurrently.
- Serialize or isolate conflicting writes to the same workspace.

### Stage 6: Replace the product shell hot paths

- Route Desktop, CLI, ACP, edit-resend, resume, and continuation through AIP.
- Project AIP state and concise presentation into the UI.
- Remove legacy task, permission, stop, completion, and delivery owners from all
  shipped entries.

### Stage 7: Migrate product identity

- Rename module, packages, commands, and remaining visible identity only after
  ownership migration is proven.
- Preserve licenses, notices, Git history, and truthful source attribution.

## 12. Gates Per Stage

### Behavior gate

Existing capability behavior and the relevant anti-shell E2E scenarios pass.

### Ownership gate

Exactly one module can create or mutate each affected product fact.

### Exit gate

The former production owner is unreachable from shipped entries for the
transferred decision.

### No-wrapper gate

No new boundary merely forwards to a complete old Controller or Runtime.

### Deletion gate

Obsolete production callers, policy branches, and adapters are removed in the
same completed stage.

### Mutation gate

Tests fail if worker facts are changed into authority, completion, acceptance,
or delivery decisions.

### Regression gate

Focused AIP tests, full Go tests where supported, `go vet`, Desktop/frontend,
Node, PowerShell, encoding, `git diff --check`, and Windows packaging checks
run at the appropriate release boundary. Environment failures are recorded,
not hidden by product code.

### Scope gate

If a stage requires a new sandbox, a new permission framework, a broad rewrite
of the mature Agent Loop, language-specific policy, or a special command
allowlist, stop and review the architecture instead of widening the patch.

## 13. Completion Criteria

Capability recomposition is complete only when:

- deleting legacy product entries leaves a complete AIP product;
- deleting legacy product policy does not affect AIP Task, Run, Authority,
  Evidence, Acceptance, Delivery, or Presentation;
- no complete legacy Controller or Runtime is reachable from shipped entries;
- retained source code supplies implementation capability only;
- Reasonix-origin code cannot independently grant Authority, terminate a Run,
  declare completion, decide Delivery, or define user semantics;
- the anti-shell E2E suite passes against retained implementations and lower
  mock capabilities;
- every migrated capability has an explicit old-owner exit proof;
- the product can read authorized artifacts, resume blocked work, preserve
  Attempt continuity, deliver to evidence strength, and run independent work in
  parallel without policy duplication.

Source text containing the historical name is not a failure when required for
license, notice, provenance, compatibility, or useful attribution. A runtime
decision owner bearing the old product lifecycle is a failure regardless of
its name.

## 14. Stop Conditions

Stop the current migration stage and report the reason if implementation would
require:

- replacing the existing sandbox;
- adding a new permission framework;
- broadly rewriting the mature low-level Agent Loop;
- adding many special command allowlists for one test;
- adding language-specific generic safety rules;
- preserving the old production owner behind a new facade;
- using UI or package renaming to conceal unresolved ownership;
- creating a third execution path.

These conditions trigger design consolidation, not another local patch.
