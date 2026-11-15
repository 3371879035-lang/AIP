# AIP Independent Outcome Axes Plan

**Status:** Completed by `8c0e06211`; evidence is recorded in
`docs/aip/AIP_INDEPENDENT_OUTCOME_AXES_STAGE_RESULT.zh-CN.md`.

**Goal:** Stop treating unavailable verification as a failed Run while keeping
explicit failed findings blocking and preserving evidence-bounded delivery.

## Ownership correction

```text
replaces: TurnHost's `verification != verified => Run blocked` shortcut
new owner: Outcome Acceptance decides whether evidence contains a required failure
retained implementation: Work Run transitions, Harness findings, Delivery records
exit proof: Host branches on authenticated Acceptance policy, not strength alone
```

Run, Verification, and Delivery remain separate facts:

- a succeeded Attempt with required verification unavailable completes the Run,
  keeps `partially_verified` or `unverified`, and offers a limited candidate;
- a required Harness failure blocks the Run for correction;
- Worker narration never changes either decision;
- `verified` continues to require at least one required pass and no unmet required
  condition.

## Implementation

1. Add a failing Outcome test proving Acceptance distinguishes required failure
   from unavailable evidence without parsing display strings.
2. Add failing Host E2E coverage for completed-but-unverified and
   completed-but-partially-verified candidate delivery.
3. Persist the authenticated Acceptance blocking decision with backward-compatible
   JSON omission for the false value.
4. Make Host block only on an explicit required failure and otherwise complete the
   Run with the Acceptance reference.
5. Allow Presentation to project a completed Run at any valid verification
   strength, stating the evidence limit without claiming checks passed.
6. Keep the adversarial Worker-done plus Harness-failure E2E unchanged.
7. Run focused tests, repeated AIP tests, `go vet`, full repository tests, and
   `git diff --check`; record unrelated baseline failures separately.

## Non-goals

- No production generic Harness, terminal, sandbox, Desktop, CLI, or ACP migration.
- No new lifecycle state or second acceptance policy.
- No model-based verification and no additional model call.
- No interpretation of programming language, command, filename, or user wording.

## Acceptance

- Required `unavailable` findings cannot block a Run by themselves.
- Required `fail` findings still block even if the Worker claims completion.
- Candidate Delivery preserves the exact verification strength and unmet limits.
- A completed unverified view never says the work passed required checks.
- The Acceptance record's blocking fact is authenticated and survives restore.
