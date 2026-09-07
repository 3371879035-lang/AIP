# AIP Authority Selection Implementation Plan

> Execute inline in this conversation using executing-plans. The user has authorized continuation; this checklist records execution, not a request for approval.

**Goal:** Compile product permission selections once, inside AIP, into the existing Scope consumed by Turn and Run Grants.

**Architecture:** authority owns profile interpretation. TurnHost receives Selection instead of a preinterpreted Scope. The same Governor binds the compiled Scope; Gate and the existing sandbox remain consumers. No legacy permission policy is imported.

**Tech Stack:** Existing Go authority, work, host, state, execution and E2E packages.

## Contract

- Protected permits reading the selected project and explicit input files and disclosing them to the selected model. It grants no writes or processes.
- Auto additionally permits Candidate writes and sandboxed processes. Network is an independent explicit option.
- Full access grants read/disclosure/write to host-provided access roots representing the user's selection, plus process, credential and external-effect capabilities. Roots are required; the compiler must not silently infer drives or home directories. Unconfined processes require the explicit network option because an unconfined process cannot guarantee offline execution.
- Custom uses a supplied Scope exactly, with the same validation. It must not implicitly add the workspace, attachments, networking or disclosure.
- A zero Selection grants nothing and preserves workspace-free chat. Unknown profiles and contradictory profile/custom fields are errors before model execution.
- Explicit input files are never generalized to their parent directories.
- Scope gains WriteRoots; NewRunGrant retains those roots and adds the Candidate only when write capability exists. Existing authenticated Grant JSON already has write_roots and keeps its format.
- A read-only Run remains valid. Run identity validation must not demand write permission.
- Continuation restores its saved Grant; a new permission selection on continuation is rejected, never silently applied.
- Terminal hard isolation is unchanged. Windows has no existing Bash hard sandbox. This stage does not claim profile buttons or process isolation are shipped.

## Files and Execution

- [x] Add authority/selection_test.go: profile capability/target matrix; exact attachments; custom disclosure separation; invalid/blank paths; explicit external write persistence; read-only Run validity. Run focused tests and retain red evidence.
- [x] Add authority/selection.go with Profile, Selection and CompileSelection(selection, workspace, inputs) (Scope, error). Reuse validateScope and canonical path functions, returning detached slices.
- [x] Extend authority.go Scope.WriteRoots validation and Run binding. Reject blank roots instead of resolving them to the process directory. Validate Run identity independently from write capability.
- [x] Change host.TurnRequest.Authority to Selection. Compile before registration/model calls, keep Scope only within preparedInteraction, and reuse it for Run admission. Reject permission replacement during continuation.
- [x] Migrate all Host fixtures to explicit custom selections; keep raw Scope only in Governor/Engine tests. There is no old Host signature or fallback.
- [x] Add E2E using real Host/Engine/file tools: Auto succeeds in Candidate; external write succeeds only under Full/Custom roots; Protected read-only Run works; attachment exploration uses Protected; continuation cannot change Grant; unknown mode produces no model calls. The read-only E2E exposed and fixed the same obsolete write requirement in execution/request.go.
- [x] Run focused tests, all AIP/cmd tests, full vet, diff check. Record exact failures or skips rather than asserting universal compatibility.
- [x] Update cutover audit and stage result with net production delta and remaining product wiring. Include coherent changes in the local stage checkpoint.

## Verification Commands

```powershell
go test ./internal/aip/authority -run 'Test(Selection|ExplicitWriteScope|ReadOnlyRun)' -count=1 -v
go test ./internal/aip/e2e -run 'TestPermission' -count=1 -v
go test ./internal/aip/... ./cmd/aip -count=1
go vet ./...
git diff --check
```

The initial tests must fail for missing compiler/Scope.WriteRoots or the old read-only Run write requirement; after implementation the same behavioral checks must pass. Desktop/CLI/ACP have no permission adapters yet, so this proves a shared Host contract, not cross-Shell product integration. Existing legacy owners remain only on unmigrated product paths.
