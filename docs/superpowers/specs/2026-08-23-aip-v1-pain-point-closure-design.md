# AIP v1 pain-point closure design

## Product boundary

Reasonix-AIP is one Reasonix-native AI programming application. It is not a
model, a second Agent service, a new programming language, or a prompt-only
wrapper. The first version exists to help professional, guided, and
foundational users express intent, let the configured model perform real
engineering work, and receive evidence they can understand without auditing
source code line by line.

The production flow is:

```text
Reasonix parent turn (L1 user relationship)
  -> understand and confirm meaning when confirmation is material
  -> freeze user semantics and authority
  -> compile a task-specific MethodGraph when needed
  -> execute L3 work packages in isolated role sessions
  -> Harness records mechanical facts
  -> evidence-driven recovery when needed
  -> independent Checker
  -> L1 evidence-based delivery in the parent turn
```

## Required v1 behavior

### L1 understanding and user interaction

L1 is the user's continuous Reasonix conversation and the task-wide
coordinator. It must explain, in language appropriate to the selected user
profile:

- what product behavior or result it believes the user wants;
- what is in scope and what must remain unchanged;
- what observable result will count as completion;
- which unresolved item is a user value, permission, or risk decision.

For ambiguous, high-impact, irreversible, or broad tasks, L1 asks whether its
understanding differs before work begins. A small reversible task may proceed
with a concise understanding receipt. L1 must not ask a non-programmer to
choose file names, frameworks, commands, or other technical implementation
details merely because those details are not yet known.

### Dynamic responsibilities

L1, L2, L3, Critic, Verifier, and Checker are responsibilities performed by
the same configured model unless the user explicitly configures otherwise.
Each responsibility receives a fresh session, PromptContract, ContextView,
tool policy, and transcript. They share published task evidence and decisions;
they do not share raw conversations, private reasoning, or hidden acceptance
assets.

Simple A0 work uses the minimum required path. L2, Critic, Research, and
additional collaboration are activated only by task complexity, ambiguity,
failure, evidence gaps, or a user request. Activation is an auditable graph
event, not a permanent fixed multi-Agent pipeline.

### Real method graph execution

For A2/A3 work, L2 may propose bounded L2, L3, Research, and Critic work
packages. The Host validates dependencies, context, tools, write authority,
artifacts, and verification references before GraphRunner compiles them.

Approved L3 work packages must execute as real graph work with individual
receipts. They must not be flattened into an unused JSON plan followed by one
unrelated generic Builder call. Read-only work may run in parallel; writes are
serialized against one cumulative candidate for the current Builder attempt.

The model cannot create governance nodes, modify FrozenTask or acceptance,
expand authority, bypass Harness or Checker, or connect to `ready`.

### Task memory and evidence

The shared memory in v1 is the current task's typed evidence: FrozenTask,
authority, project facts, published decisions, MethodPlan revisions,
CandidateCheckpoint, failures, command observations, risks, and accepted user
answers. Each role receives a role-specific projection assembled at invocation
time.

Historical runs remain audit records and are not automatically injected.
Automatic Skill/Plugin generation, cross-project learning, and autonomous
self-improvement are outside v1.

### Failure recovery

A failed Harness result must publish enough safe stdout, stderr, runtime,
candidate, lifecycle, and verification evidence to distinguish at least code,
path, dependency, platform, acceptance, user-value, and unknown failures.

Before another write attempt, L2/Critic must cite the previous failure, list
competing explanations, identify missing discriminating evidence, and propose
a material MethodDelta. Read-only inspection or research does not consume a
Builder attempt. GraphRunner rejects a retry when method, candidate, and
evidence are materially unchanged, except for a bounded Host-classified
transient failure.

### Honest delivery

Harness alone establishes mechanical verification. Checker independently
reviews frozen semantics, the diff, and published results. L1 explains the
result but cannot promote unknown or failed work to success.

For a new implementation, delivery describes the created files, modules, and
their functions. For an existing project, it describes affected modules and
changed behavior rather than asking the user to compare source line by line.
It also gives reasons, tradeoffs, alternatives, risks, reversibility, actual
verification, unresolved items, and evidence references. Every terminal state
receives a delivery report.

## Explicit v1 deferrals

The first version does not add DSpark serving, ANN or brain simulation,
symbolic regression, automatic Skill/Plugin creation, automatic historical
experience injection, Agent self-iteration, full feedback learning, small
model orchestration, reinforcement-learning functionality, a new UI, or a new
language. Explicit low-risk presentation preferences may use Reasonix's
existing feedback memory only for L1 output.

The cited neuroscience and systems papers contribute only three bounded
engineering ideas: event-triggered collaboration, gathering discriminating
evidence before action, and detecting repeated failed methods. They are not
implemented as biological claims or new cognitive modules.

## Completion standard

A successful compile, mock fixture, or first passing build is not completion.
Version one is complete only when the production Reasonix path, deterministic
and repository-wide regressions, packaged CLI/Desktop application, isolated
startup smoke, and at least one controlled complex real-model task agree with
the same source revision and acceptance record. Any observed AIP defect is
fixed and rerun through the relevant gates before release.
