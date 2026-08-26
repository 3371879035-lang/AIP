# AIP v1 first-round completion plan

> Execute in `aip-v1-native-integration`. Preserve existing untracked
> `artifacts/`, caches, and historical experiment evidence. Do not add V2
> features such as automatic skills, cross-project learning, small-model
> routing, or reinforcement-learning support.

**Goal:** Ship `AIP v1.0.0-alpha.1` as an independently branded, practical
human-AI programming tool. A normal programming turn uses a parent Agent Loop;
L1 is a responsibility rather than a mandatory extra model call, and L2 is
optional planning and recovery support.

**Core flow:**

```text
user -> L1 human contract -> parent Agent Loop <-> optional L2
     -> Harness -> assurance-driven fresh-context checker -> L1 delivery
```

## Task 1: Create thin L1 intake and interaction policy

- Add `chat`, `explore`, and `execute` routing. Project ideas and feasibility
  requests use read-only `explore`; clear implementation requests use
  `execute`; ordinary discussion remains ordinary chat.
- Add a task-local interaction policy for task mode, clarification, explanation,
  and delivery depth. It changes only L1 presentation and never frozen
  semantics, tool authority, Agent Loop context, L2, Harness, or Checker.
- For clear A0/A1 execution requests, derive the human contract without a
  separate alignment or spec-checker call. For complex, high-risk, from-zero,
  or materially ambiguous work, L1 restates the intended result and asks one
  value question or confirmation at a time.
- Store only explicit user interaction preferences through Reasonix
  `TypeFeedback`; project preferences affect L1 only. Do not prompt for feedback
  automatically and do not infer a fixed user persona.

## Task 2: Make the parent Agent Loop primary and L2 optional

- Keep the parent Reasonix session as the continuous execution session. Do not
  create a production Builder/L3 personality; legacy receipt labels remain
  readable only.
- Freeze user goals, observable outcomes, non-goals, authority roots, and
  acceptance. Do not freeze file selection, command choice, algorithm, or
  implementation plan.
- Use `AuthorityEnvelope` root containment and denied-root filtering so the
  Agent Loop can select project files and project-local commands while the Host
  continues to block global installs, dangerous operations, unapproved network
  writes, and protected paths.
- Activate L2 only for an explicit planning/research request, a structured
  request from the parent Agent Loop, high-risk complexity, a capability gap, or
  repeated meaningful failure. L2 can research and publish a read-only
  `MethodPlan`; it cannot write, widen authority, or declare success.
- Preserve a cumulative candidate checkpoint across at most three write
  attempts. Classify missing Docker, gamecore, network, or human setup as a
  human prerequisite without consuming an attempt.

## Task 3: Make verification proportional and delivery honest

- Let Harness remain the sole technical-fact and `verified` authority.
- Introduce a checker policy: A0 with fully mechanical acceptance skips the
  fresh checker; A1 runs it only when mechanical proof is incomplete; A2-A4 run
  it; A4 also requires human acceptance. A skip produces mechanical evidence
  accepted by DeliverGate.
- Ensure the checker sees only the frozen task, diff, artifacts, and Harness
  evidence, never the execution transcript or hidden acceptance.
- Route every terminal state through L1 delivery. New work is explained by
  files, modules, and functions; modifications by modules and behavior changes.
  Include rationale, alternatives, risks, rollback, actual evidence, and clear
  unknowns. Do not claim a numerical success estimate without an evidence base.

## Task 4: Test, package, and establish the experiment loop

- Add unit and integration coverage for the three route modes, thin-L1 path,
  complex confirmation, task-local style changes, explicit preferences, optional
  L2 activation, parent-session execution, authority containment, human
  prerequisites, repeated-method rejection, checker policy, and all terminal
  deliveries.
- Verify equivalent user value choices preserve `FrozenTaskHash`; interaction
  policy must not influence acceptance, authority, implementation, or outcome.
- Run focused tests after each change, then the AIP suite, full Go suite, vet,
  Desktop tests, frontend tests/build, Node/PowerShell/pytest checks, and
  `git diff --check` with visible progress.
- Build CLI and Desktop from one verified revision, create a manifest,
  SHA-256 values, portable archive, rollback archive, and isolated startup
  smokes. Update the alpha acceptance record with observed facts only.
- After the software release, run the bounded MoE experiment using a fresh
  profile and worktree. The first run is capped at CNY 2; one defect-only rerun
  keeps the total at CNY 4. Experiment results drive later patch releases and
  do not turn an unproven research result into a release claim.
