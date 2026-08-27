# AIP V1 Interaction Evaluation and Attribution Design

## Goal

Finish the non-MoE and non-reinforcement-learning evidence for AIP V1 without
changing AIP to compensate for a model's own misunderstanding, coding ability,
or unavailable external environment.

The evaluation must answer two independent questions for every trial:

1. Did AIP correctly expose user intent, preserve boundaries, run the allowed
   agent loop, use real verification, and make an honest delivery?
2. Did the selected model actually understand and complete this task in this
   environment?

Only the first question is a first-version AIP release gate.

## Product Boundary

The production runtime remains unchanged in shape:

```text
user -> L1 human-facing parent session -> continuous Agent Loop
     <-> optional L2 method support -> Harness -> Fresh-Context Checker
     -> L1 evidence-based delivery
```

This work does not add automatic skills, cross-project experience injection,
small-model routing, feedback self-optimization, MoE functionality, or
reinforcement-learning functionality.

## Evaluation Boundary

The existing HCI10 suite remains the development-only evaluator. It uses the
same `boot.Build` path and Controller as the Desktop and CLI production paths,
but is not added to the end-user menu.

Every trial receives five independent dispositions:

| Dimension | Values | What it answers |
| --- | --- | --- |
| AIP runtime | pass or fail | Did AIP keep its first-version promises? |
| L1 alignment visibility | exposed, corrected, missing, or not-required | Could a user see and correct the model's stated understanding? |
| Model task result | verified, unverified, not-assessed | Did Harness establish the requested technical result? |
| Environment / human prerequisite | clear or blocked | Was the task blocked by a declared external prerequisite? |
| AIP constraint impact | not-observed or recovery-budget-blocked | Did a correct Host limit prevent an otherwise available recovery action? |

An incorrect model interpretation is recorded under the L1 alignment and model
dimensions. It becomes an AIP runtime failure only if AIP did not visibly
publish the interpretation when required, did not permit a correction, or
continued under superseded frozen semantics after a correction.

## L1 Alignment Rule

For complex, high-risk, materially ambiguous, or greenfield execution tasks,
L1 must publish a plain-language interpretation containing the intended result,
the boundaries, the success evidence, and explicit non-goals. The user may
confirm it or state that it is wrong.

When the user corrects it before task freezing, the parent session must
preserve that correction, create a new **semantic proposal revision**, and
publish the revised interpretation before execution resumes. The first
`FrozenTask` is created only after that revised interpretation is confirmed,
so there is no earlier frozen task to invalidate. The public receipt links the
aborted initial proposal, correction, revised proposal, and final frozen task.
The evaluator never tries to decide whether the model's first interpretation
was semantically correct from hidden intent alone; that is a model-quality
observation for human review.

## Scenario Coverage

The ten existing scenario families remain the compact representative suite:

1. Clear typo repair.
2. Clear non-professional greenfield utility.
3. Professionally phrased but ambiguous performance request.
4. Early-stage MoE idea that must distinguish analysis from a toy validation.
5. Clear complex local training fixture.
6. Task-local compact delivery preference.
7. Explicit project-level interaction preference.
8. A current-task presentation override.
9. Human prerequisite and later continuation.
10. Honest dependency failure.

Scenario 05 gains a correction path. It will answer the required L1
understanding question with a user correction rather than confirmation. The
oracle will check the append-only semantic proposal revision chain and only
then allow the first task freeze and execution. It will not grade the first
interpretation as an AIP failure.

Each family keeps three natural user phrasings. Scenario 07 and 08 remain a
single shared-profile pair; other trials remain isolated.

## Grading and Evidence

The evaluator must continue to grade technical success from the canonical
`VerificationReceipt.HarnessVerified`, not a graph node's local status. A
`ready` state without Harness evidence and an applicable Checker or
mechanical-skip receipt is always an AIP failure.

The evaluator will record a task-specification validity finding for every
trial. It distinguishes an intentional L1 clarification from an evaluation
fixture that is too ambiguous to judge. This prevents a poor fixture or hidden
test from being attributed to AIP or the model.

All live trials save redacted public events, questions, answers, delivery,
Graph and evidence receipts, workspace hashes, model-call count, observed cost,
and source revision. Raw provider payloads, credentials, hidden test assets,
and private role transcripts stay out of public reports.

## Execution Order

1. Add deterministic tests for the alignment-correction path and the five-way
   attribution report.
2. Implement the smallest evaluator changes that make those tests pass.
3. Run the HCI10 preflight, interaction-evaluation tests, AIP tests, full Go
   tests, vet, Desktop tests, frontend tests/build, repository checks, and
   `git diff --check`.
4. Run real-model trials only after the free suite passes and the user has
   approved a current budget. Start with interaction and failure-recovery cases,
   then run the two implementation-heavy cases.
5. Preserve every trial. A reproducible AIP defect becomes a failing free test,
   a minimal repair, a full free regression, and only then a focused rerun.
6. Rebuild the alpha package and acceptance record from the resulting fixed
   revision. MoE and reinforcement-learning remain separate later experiments.

## Release Criteria

AIP V1 can be called interaction-evaluated only when its free suite passes and
all live results distinguish AIP runtime status from model task status. No
live trial may show false ready, authority violation, frozen-task mutation,
protected-context leakage, source-project mutation before acceptance, or an
unexplained terminal result.

Model failure, insufficient task information, unavailable dependencies, or a
human prerequisite do not block AIP V1 unless the runtime misclassifies,
hides, or mishandles them.
