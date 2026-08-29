# AIP V1 Final Closure Design

## Goal

Freeze a release-quality AIP V1 without adding new cognitive features. The
release must have one AIP-owned product entry, one parent-session execution
path, a user-only command surface, current acceptance evidence, and matching
source, package, installation, and Git identities.

## Selected Design

The AIP executable remains the product composition root. Every controller
created for the AIP CLI is assembled through one product-aware build helper
that enables the native AIP TurnHost. The upstream command remains available
as a separate compatibility product and does not inherit AIP ownership.

The native Reasonix worker becomes a strict adapter over the parent
`RuntimePort`. A missing parent runtime is a fail-closed assembly error; the
adapter must not create an independent Builder controller as a fallback.
GraphRunner remains the only execution state authority and Harness remains the
only source of verified environment facts.

Development smoke and corpus commands move out of the public `aip` dispatcher.
Their implementations remain available to a dedicated development binary so
the release executable no longer imports deterministic fixture packages or
advertises evaluator commands to users.

## Alternatives Considered

1. Set `ForceNativeAIP` in one existing option literal. This is small, but it
   leaves product ownership implicit and makes another missed call site likely.
2. Add one AIP product build boundary and require `RuntimePort` in the native
   worker. This is selected because it removes both observed bypasses without
   creating another runtime.
3. Rename the Go module and rewrite all inherited packages. This has a large
   migration blast radius, does not fix control ownership, and is deferred.

## Product Boundaries

- Desktop, interactive CLI, one-shot CLI, and ACP must enter AIP exactly once.
- Chat does not create FrozenTask, Harness, Checker, or an extra model call.
- Explore remains read-only until the model requests execution.
- Execute uses the existing parent Agent Loop, GraphRunner, Harness, and
  risk-based Checker.
- The public CLI retains user operations such as `run`, `status`, `trace`,
  `review`, `accept`, `reject`, and `rollback`.
- Evaluation fixtures are development dependencies only.

## Verification

Deterministic tests first prove CLI composition, missing-runtime failure, and
the absence of evaluator commands from public help. Full Go, vet, Desktop,
frontend, Node, PowerShell, encoding, and diff checks follow.

After free checks pass, a small real-model gate covers chat, explore, simple
execute, corrected complex understanding, repeated failure diagnosis, and an
environment prerequisite. Results are attributed separately to AIP, model,
and environment; fixed wording is not an oracle.

## Release

Acceptance documentation and manifests must cite the final source revision.
The installed Desktop and CLI must match the candidate hashes. The release is
tagged only after verification; prior Alpha.7 and Alpha.8 candidate tags remain
available as rollback history.

