# AIP Existing Permission Reuse Implementation Plan

> Execute inline using executing-plans. The user approved the open-execution design and reuse of existing open-source permissions on 2026-09-08.

**Goal:** Use the existing Reasonix-source permission.Policy instead of AIP-specific default read allowlists and network-coupled local execution consent.

**Architecture:** Authority binds a detached, authenticated Policy to its existing Grant. The existing evaluator owns tool allow/ask/deny semantics; AIP retains subject identity, explicit capability choices and write scope. No new evaluator, sandbox or Controller adapter.

**Tech Stack:** Existing Go permission, authority, execution, interaction and state packages.

## Approved Scope

- Standard profiles allow ordinary local reads and model-facing reads without evidence-path registration. Explicit Policy rules can restrict them; custom root-only grants remain restricted.
- Protected remains non-writing. Auto and FullAccess allow normal task execution using available native infrastructure, including trusted local processes where hard confinement is unavailable.
- FullAccess does not require extra write roots: candidate writes already have an authorized isolated workspace. Additional roots extend writes only when explicitly supplied.
- Network selection does not determine local process consent. A host process does not provide hard offline or filesystem isolation; retain the existing boundary facts and disclose that limitation in the execution context.
- Store the optional existing Policy inside signed Grant JSON. Nil retains historical root semantics; do not silently migrate old grants. Clone all mutable rule slices. Custom explicit restrictions remain authoritative.
- Do not change verification evidence scope, acceptance, artifact integrity, plugins or product entry cutover in this slice. Those are not ordinary parent-task reading permissions.
- No new permission types, language rules or dependency downloads. Reuse current internal/permission code without modifying its evaluator.

## Execution

- [x] Add regression tests using existing APIs: standard profiles can read an unrelated ordinary local file; FullAccess needs no extra write roots; offline FullAccess can run an actual harmless local command. Red: all three profile reads denied, roots required, offline local process capability absent.
- [x] Bind optional permission.Policy through Scope, GrantSpec, signed wire and Turn/Run construction. Validate and detach policy data; route tool decisions through Policy.Decide. Preserve nil-policy behavior.
- [x] Replace standard-profile read path lists with the shared policy; remove offline/process coupling and mandatory extra full-access roots. Keep explicit write scopes and zero-selection behavior.
- [x] Add real Host/Engine/file and shell regression; assert actual model tool results, unchanged external/source files, preserved denies after restore, no capability escalation through policy or continuation.
- [x] Regression exposed the verifier inheriting broad parent reads. Restrict only the existing inspection Gate to sealed candidate and disclosed inputs; normal task reads and parent Grant are unchanged. Keep role separation without a new policy evaluator or persisted state.
- [x] Independent review exposed reader identity, alias fallback and exact-file workspace admission regressions. Preserve upstream actual-tool semantics, reject accidental persistence of SessionAllow, and consolidate Grant and ingress scope checks into existing validatedScope rather than adding per-entry fixes. Red/green regressions cover each case.
- [x] Run focused tests, full AIP/cmd tests, existing permission tests, go vet and diff check; independent review. Final AIP/permission/cmd and full vet pass. Full repository runs retain legacy timeouts and Windows symlink/SSH failures in the stage report; no claim of a green release. Product entry cutover remains pending.

## Commands

Use C:/Users/huani/.cache/aip-dev/go1.26.5/bin/go.exe:

```powershell
go test ./internal/aip/authority -run 'TestOpenProfile' -count=1 -v
go test ./internal/aip/e2e -run 'TestOpenProfile' -count=1 -v
go test ./internal/permission ./internal/aip/... ./cmd/aip -count=1
go vet ./...
git diff --check
```

Expected red assertions: ordinary external read denied; FullAccess requires roots; offline process denied on a host without hard sandbox. Green assertions must inspect actual file/tool results, not only permission fields.
