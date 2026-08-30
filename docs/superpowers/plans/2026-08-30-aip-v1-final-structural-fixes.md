# AIP V1 Final Structural Fixes Implementation Plan

**Goal:** Close the reproducible V1 defects without adding scenario-specific routes or a second runtime authority.

## Constraints

- Do not run the reinforcement-learning or MoE experiments in this change.
- Preserve `GraphRunner` as the task-state authority and Harness as the verification authority.
- Reuse the existing directory-level `AuthorityEnvelope` and dynamic command gate.
- Replace obsolete production behavior in the same change; do not keep parallel paths.
- Do not add language-specific, project-type-specific, or Chinese-phrase routing rules.

## Work Items

### 1. Materialize the authorized project closure

- Add a failing native regression showing that an exact task scope inside a Go package still needs authorized project metadata such as `go.mod` in the isolated workspace.
- Validate the original exact discovery snapshot before isolation.
- Materialize all non-denied files visible through the existing read roots, while keeping the approved write scope and acceptance contract unchanged.
- Remove the coordinator's exact-path-only materialization responsibility.
- Re-run native coordinator and workspace tests.

### 2. Reproduce remaining command and simple-task failures

- Re-run deterministic README and service-prerequisite paths after the project-closure fix.
- Change production code only if a remaining failure identifies a generic broken authority or verification responsibility.
- Do not add command or file-type exceptions; the worker already has a bounded dynamic-command gate.

### 3. Replace phrase-based preference capture

- Add a structured parent-session tool for saving an explicit communication preference as project-scoped `TypeFeedback`.
- Bound and validate the tool input, and keep the saved preference projected only to L1 interaction.
- Remove the controller's pre-routing phrase matcher and update tests so every preference turn enters `AIPTurnHost` exactly once.
- Verify that current-task overrides do not mutate the long-term project preference.

### 4. Repair evaluator evidence quality

- Make the simulated user answer any valid single clarification from hidden state instead of matching scenario-specific question identifiers.
- Record native currency separately from normalized CNY cost and reject mixed-currency arithmetic without an explicit conversion.
- Add deterministic evaluator regressions for both behaviors.

### 5. Verify and assess release readiness

- Run affected package tests first, then AIP, full Go, `go vet`, Desktop, frontend, Node, PowerShell, encoding, and `git diff --check` regressions.
- Record production additions/deletions, removed paths, model-call delta, and state-authority count.
- Re-run only the affected paid text scenarios after free tests pass; retain all earlier failures and classify new failures as AIP, model, environment, evidence, or research issues.
- Build or install a new V1 candidate only after the complete regression is green.

