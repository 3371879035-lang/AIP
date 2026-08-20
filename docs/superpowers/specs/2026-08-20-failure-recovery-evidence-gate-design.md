# Failure Recovery Evidence Gate

## Purpose

This change addresses the observed AIP MoE recovery failure where the Harness
published only `stderr`, hiding the actionable failure in `stdout`. A later
Builder attempt was then spent making diagnostics visible rather than repairing
the task.

The runtime must distinguish a code change from an evidence gap before it
reserves another Builder attempt. It remains a bounded recovery feature, not a
general information-sampling policy.

## Boundary

The Harness remains the source of execution facts and ready state. L1, L2, and
L3 retain independent sessions and role-specific views. The new inspection
path may read only Host-owned published evidence. It cannot mutate the
workspace, frozen task, acceptance, scope, permissions, or graph success
state.

## Design

Failed public commands publish bounded and credential-redacted `stdout` and
`stderr` independently. The publication also carries a safe projection of any
Host-owned runtime-environment receipt: the contract hash, image reference,
container mount destinations, expected paths, observed mounts, and inspection
result. It never contains environment values, command text, raw private
transcripts, hidden evidence, or arbitrary workspace files.

L2 Outcome Critic emits a structured failure evidence assessment alongside its
existing findings. The assessment classifies the current failure as
implementation, runtime-path, dependency, platform, acceptance, user-value, or
unknown; declares whether the published evidence is sufficient; names missing
discriminating evidence; and says whether a code change is required. The Host
validates only allowed evidence identifiers and actions.

`outcome-inspect` is a Host-only graph node. L1 or L2 may select
`inspect_runtime`; the node records a deterministic inspection receipt over the
current candidate checkpoint, target lifecycle, public command streams, and
safe runtime receipt. It then returns to Outcome Critic. It does not invoke a
model or consume a Builder attempt. An identical inspection input is never
repeated, and each failed attempt permits at most two inspections.

An inspection receipt is an event, not a durable dependency. When a later loop
restarts one of its consumers for a new Builder attempt, GraphRunner resets the
event-only node together with that consumer. The receipt remains in the
evidence store for audit, but its old signal cannot wake Outcome Critic during
the new attempt.

All routes back to L3 are guarded by the same Builder attempt ledger. Once the
ledger or graph loop capacity is exhausted, L1/L2 cannot route to `precheck`.
The Host creates an accurate terminal L1 delivery report instead.

## MoE Replay Closure

The bounded real MoE replay exposed a third recovery class: the selected
frozen Python environment did not contain a required dependency. This is not a
code defect and is not safely repaired by generic web research, because the
frozen task did not authorize installing dependencies or changing the runtime.
For a sufficient `dependency` or `platform` assessment, the Host now routes
both `retry_l3` and direct `research` proposals to `ask_user`. The user may
stop or create a new revision; the current run never spends another Builder
attempt on environment work outside its frozen authority.

The Harness records target lifecycle before applying the Verifier's frozen
public acceptance patch. A test expected to be created therefore remains
`expected-absent-at-baseline`, rather than being mistaken for a pre-existing
project regression. Public `attempt-N-commands.json` and
`attempt-N-feedback.json` are redacted projections containing independent
stdout/stderr streams and safe runtime receipts. Their raw counterparts remain
Host-private execution state and are not injected into any role ContextView.

Terminal L1 delivery reports distinguish Worker implementation files from
Verifier-owned frozen acceptance assets. The latter explain what AIP checked;
they are never represented as code written by L3.

## Verification

Regression tests cover mixed stdout/stderr diagnostics, redaction, safe
environment projection, graph traversal through `outcome-inspect`, inspection
limits, Builder ledger enforcement, and terminal reports. Replay fixtures model
the Guided MoE missing-module failure and the Expert MoE exhausted-replan
failure. Windows native-graph smoke tests explicitly use the same host-owned
isolated-workspace fallback as the production CLI, rather than relying on a
transient AppContainer probe. This keeps commands confined to an AIP source
snapshot and records the weaker confinement mode; it does not turn a failed
preflight into success. A later bounded real rerun is permitted only after free
regression tests pass.
