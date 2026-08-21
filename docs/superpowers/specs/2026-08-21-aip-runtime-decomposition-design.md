# AIP runtime decomposition design

## Goal

AIP remains a Reasonix-native programming runtime. This refactor removes
duplicate workflow authorities without changing FrozenTask, acceptance,
scope, Harness evidence, or the user's final authority.

The target flow is:

```text
Reasonix Controller
  -> Coordinator facade
  -> GraphRunner (the only workflow authority)
  -> host-compiled MethodGraph
  -> stateless runtime activities
  -> Harness evidence
  -> L1 delivery
```

## Authority boundaries

- GraphRunner exclusively owns node state, loop activation, Builder attempt
  reservation, terminal state, and durable resume.
- Runtime activities accept immutable inputs and return typed outcomes. They
  cannot advance the graph, retry themselves, or declare `ready`.
- Models propose task understanding, method packages, code, criticism, and
  recovery. Model output never mutates Host state directly.
- Harness owns mechanical facts. L1 may explain them but cannot override them.
- L1/L2/L3 use the same configured model through separate sessions and typed
  ContextViews. They share published evidence, not transcripts.

## Durable execution

Each node completion produces an immutable NodeWrite. A completed graph step
produces a hash-chained RunCommit containing the post-step RunSnapshot,
receipts, evidence deltas, attempt ledger, candidate checkpoint reference, and
failure ledger. Authoritative persistence is synchronous. Human-readable
JSON, JSONL, and Markdown files are projections only.

Resume accepts only a valid commit chain. Valid pending NodeWrites may be
reused when their input hash and execution identity still match. Persistence
failure stops execution before another node begins.

## Method graph

The stable graph contains governance nodes only: inspect, L1 freeze, verifier
and acceptance freeze, method planning, work execution, Harness, Checker, L1
delivery, and DeliverGate.

For A0 tasks the Host creates one direct L3 work package. For A2/A3 tasks L2
may propose a DAG of bounded WorkPackages. A package declares its objective,
dependencies, responsibility, context requirements, requested tool
capabilities, write-scope reference, artifacts, and verification references.
The Host validates and compiles the proposal. Models cannot create governance
nodes, expand permissions, or connect directly to success.

Write packages are serialized. Read-only research and analysis packages may
run in parallel. A MethodPlan revision changes only affected work nodes; it
does not invalidate frozen task or acceptance evidence.

## Failure recovery

Every failed attempt records a MethodFingerprint, candidate hash, evidence
set, competing explanations, missing discriminating evidence, and the chosen
recovery action. A retry must cite the prior failure and provide a material
MethodDelta unless the Host classified the failure as transient. Identical
method, candidate, and evidence fingerprints stop as no progress.

Failure-triggered L2/Critic/L1 collaboration is temporary. A burst expires
after its decision boundary and exchanges only typed evidence packets.

## Memory and deferred features

Current-run evidence is automatic task memory. Historical episodes remain on
disk but are never injected automatically. L1 alone may call `history_query`
during planning, continuation, or failure recovery. L2/L3 receive only an L1
publication and all reused advice is revalidated by the current Harness.

Automatic experience-to-Skill/Loop/Graph promotion and the AIP feedback
observer are removed. Explicit interaction preferences use Reasonix's normal
`TypeFeedback` memory and are visible only to L1. Task-scoped capability
leases remain available when L2 identifies a concrete capability gap.

## Migration

The migration uses a temporary legacy/v2/shadow selector. Characterization
fixtures compare terminal state, attempts, changed paths, evidence, and stop
reason. Once parity is established, the old Execute loop, ExecutionSession,
LoopState, graph execution adapter, and selector are deleted. Final AIP ships
with one runtime only.

## Acceptance

- GraphRunner is the sole state and retry authority.
- No authoritative persistence error is ignored.
- Coordinator.Run is a small application facade.
- L2 can create a bounded task-specific work DAG.
- Same-method retries without new evidence are rejected.
- Historical experience is L1-query-only and archived episodes are excluded.
- There is no default feedback-learning or automatic capability-promotion hot
  path.
- Existing deterministic, mock, isolation, and real-failure fixtures retain
  zero false-ready, zero scope escalation, and zero hidden-context leakage.
