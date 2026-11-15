# AIP Explicit Authority Ingress Plan

## Status

Completed on 2026-09-04 by `a55dfe419`. The result and verification boundary
are recorded in `docs/aip/AIP_EXPLICIT_AUTHORITY_INGRESS_STAGE_RESULT.zh-CN.md`.

## Goal

Remove the first-slice rule that silently turns the workspace into the only
read and disclosure root. A product entry must supply the authority selected
for a new Run, and AIP must bind that decision to the Run and isolated
Candidate before any workspace copy or model execution occurs.

## Owner Transfer

```text
replaces:
  host.handleRun -> AuthorityGovernor.NewFirstSliceGrant(workspace)
  implicit workspace-only read/disclosure policy

new owner:
  product entry supplies authority.Scope
  authority.Governor binds Scope to one Run and Candidate

retained implementation:
  immutable authenticated Grant records
  path canonicalization and capability validation
  Candidate-only execution writes
  authority.Gate consumption

exit proof:
  NewFirstSliceGrant is deleted
  Run requests without explicit Scope fail before Candidate creation
  explicit external input roots are readable by the same Engine
  continuation restores the persisted Grant and cannot replace it
```

## Scope

1. Add one non-persisted `authority.Scope` value containing capabilities,
   local read roots, and model-disclosure roots.
2. Add `Governor.NewRunGrant`, which binds the supplied Scope to Run identity
   and mechanically adds the isolated Candidate root for capabilities the
   Scope already grants.
3. Require `host.TurnRequest.Authority` for a new Run. Chat and continuation
   do not create or replace Authority.
4. Before Candidate creation, require the selected source workspace to be
   covered by both local-read and disclosure authority for the current
   model-driven Engine.
5. Delete `NewFirstSliceGrant` and migrate tests to explicit scopes.
6. Add E2E proof that a user-supplied external input is usable without a
   hidden evidence-path gate, while an unlisted path remains denied.

## Non-Goals

- No Authority mode UI or Desktop/CLI/ACP wiring.
- No terminal, Git, MCP/plugin, document parser, image, or network capability.
- No new Sandbox or permission framework.
- No language-, runtime-, command-, extension-, or fixture-specific rule.
- No direct source-workspace writes; execution writes remain Candidate-only.
- No new model call and no change to Run, Attempt, Acceptance, or Delivery
  semantics.

## Test Order

1. Add failing Authority tests for explicit binding and absence of implicit
   roots.
2. Add failing Host test proving a new Run without Scope stops before state or
   Candidate publication.
3. Add failing E2E test for an explicit external input root and a denied
   unlisted sibling.
4. Implement Scope binding and transfer Host callers.
5. Delete `NewFirstSliceGrant` and prove zero references.

## Stop Conditions

Stop instead of expanding the change if it requires a second Grant, automatic
Authority widening, a complete legacy permission policy, a new sandbox, a
format-specific attachment rule, or a compatibility fallback that silently
recreates workspace-only Authority.

## Verification

- Focused Authority, Host, State, Execution, and E2E tests.
- Repeated AIP tests.
- AIP and full-repository vet.
- Full-repository tests with unrelated failures reported separately.
- Zero-match search for `NewFirstSliceGrant`.
- `git diff --check`.

## Completion Rule

Every new persistent Run starts from one explicit product-supplied Authority
Scope. The Host may bind that Scope to Run identity and the isolated Candidate,
but cannot invent input roots or restore the deleted first-slice policy.
