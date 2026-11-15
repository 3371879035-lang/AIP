# AIP Independent Inspection Harness Implementation Plan

> Execute the approved capability migration using executing-plans; require an independent ownership review before a completion claim.

**Goal:** Replace mandatory application-supplied verification stubs with a concrete, fact-grounded inspection Harness, without changing completion ownership.

**Architecture:** Reuse `agent.RunProtocol`, existing local inspection tools and the existing AIP Authority Gate in a fresh verification context. Harness reports findings; Outcome Governor remains the only Acceptance owner. Host supplies the persisted Run grant and checks the candidate seal before and after verification. No Worker conversation, claims, or private reasoning enter the checker.

**Tech Stack:** Existing Go packages, Provider protocol, toolset, artifact Inspector, authenticated Work/Authority/Outcome records.

## Scope and replacement

Replaces: `cmd/aip.Compose` requiring every caller to provide a Harness implementation. The default will be a concrete independent inspection implementation, with explicit injection retained for tests. It is not a fallback when verification fails.

Retains: existing Gate, filesystem tools, artifact materialization, Agent Loop protocol, Outcome ownership and independent state axes. No new sandbox, permission interpretation, language defaults or scenario routing.

Dynamic process verification is not closed by this slice. Executing tests can create caches and outputs; it needs an isolated verification workspace, not writes to the sealed candidate. Inspection must honestly leave runtime-only claims unavailable. The implementation does not claim independent model judgment is an infallible semantic oracle.

## Tasks

- [x] Add red regressions: composition without supplied Harness; checker outage preserves candidate and blocks the same Run for verification-only resume.
- [x] Add `outcome.InspectionHarness`, using current-turn successful tool results as mandatory references for positive/negative findings. Reject fabricated/duplicate observation references, unknown JSON fields and unsupported tool calls. Keep observed output separate from model explanation in persisted detail.
- [x] Replace raw VerifyRequest paths/IDs with the existing authenticated Grant, Run, Attempt and Candidate; validate lineage, contract identity and candidate read/disclosure access before any model call. Host validates candidate seal and input identity around the Harness call.
- [x] Wire default Harness in Compose using a verification Provider, defaulting to the execution Provider with a fresh context. Reject simultaneous explicit Harness and verification Provider.
- [x] Record checker errors as unavailable, block Run, allow limited candidate delivery; explicit continue rechecks the same sealed Attempt without executing Worker again. Never persist raw provider errors that can contain secrets. Cancellation uses bounded finalization only after integrity validation.
- [x] Add concrete E2E: Worker says done, independent checker reads real candidate and rejects it; missing evidence cannot become verified; no worker context leakage; denied disclosure and forged authority cannot obtain reads; checker cannot mutate candidate; no shared observation state between verifications.
- [x] Run AIP and composition regression, targeted repeat checks, root vet and diff check. Independent review covers authority, evidence provenance, context isolation and error recovery. Three review findings were reproduced and resolved. Full-root test compilation passes; full-root test execution was not repeated.

## Acceptance boundary

Success means a real isolated inspection capability is reachable from the composition root and is governed by existing AIP state/authority. It does not mean the generic command Harness, product CLI, ACP, Desktop, Windows installation or entire fusion is finished. Existing full-repository environment failures remain separately tracked.
