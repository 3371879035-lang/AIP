# AIP minimal execution

Approved direction: simplify the existing production path following DeepSeek
Harness, rather than add a parallel runtime or another product mode.

## Contract

- Ordinary conversation ends with text; structured calls are for task actions.
- Existing Work, Authority and Outcome remain the only decision owners.
- Execution receives observed project facts, chooses HOW and inspects existing
  responsibilities before changes. No mandatory planning model or language.
- Repeated failed changes warrant fact-isolated diagnosis, including failures
  inside one model/tool loop. A structural diagnosis may revise the approach
  within the same task and authority; it is not an instruction to stop forever.
- Reuse existing tools, process enforcement, provider and diagnosis code.
- No new sandbox, command allowlist, user class or creator-mode subsystem.

## Work

- [x] Text-first conversation and regression coverage.
- [x] Carry authorized observations into execution; concise architecture guidance.
- [x] Reuse diagnosis at execution checkpoints and allow structural repair.
- [x] Deterministic and real-model verification; record limits and results.

## Rulings

- User requested implementation of the in-chat plan and explicitly asked for
  minimal design overhead. This short contract is the execution record.
- One opaque shell script may contain several edits/checks. Observations between
  tool calls do not prove how many repair cycles happened inside that script.
- A nonzero exit is not automatically a failed implementation. Diagnosis is an
  assessment of observations, never a completion or permission decision.
- Preserve pre-existing dirty changes; no installation or publication yet.
- Explicit continuation keeps the diagnosis and inspects unresolved prerequisites;
  it is not proof they are resolved. Semantic/no-change findings remain paused.
- Captured checkpoints use the existing Evidence ledger and bounded durable
  finalization. They are observations, not a new Attempt or lifecycle owner.

## Evidence

Focused red/green regressions: plain replies without a forced tool, factual
context handoff, structural continuation, and same-Attempt repair diagnosis.
The review interrupts queued calls so recommendations reach the model before
another edit. Twelve real-provider cases produced expected outputs; four code
candidates are partially verified, not fully verified. Related Go tests, vet,
seven frontend tests and both candidate builds passed after the final fixes.
The repository-wide sweep still has the documented old experiment and Windows
symlink-privilege failures; installation and GUI launch were not verified.
See docs/AIP_MINIMAL_EXECUTION_20260921.zh-CN.md.

## Delivery follow-up

User approved continuing to delivery after the candidate report. Preserve the
existing installation as rollback, verify native launch/application, and publish
the source checkpoint on the existing branch. Additional findings and honest
real-provider outcomes are in docs/AIP_MINIMAL_RELEASE_20260921.zh-CN.md.
