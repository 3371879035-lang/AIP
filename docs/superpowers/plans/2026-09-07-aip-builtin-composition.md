# AIP Built-in Capability Composition Plan

> Execute inline using executing-plans under the approved capability migration contract.

**Goal:** One workspace-bound built-in assembly implementation used by AIP and remaining legacy callers, with explicit tool availability separate from Authority.

**Architecture:** Move boot's built-in registration responsibility into internal/aip/toolset using the mature builtin.Workspace implementations. Delete boot.addBuiltins and its process-cwd fallback; boot already resolves an explicit workspace. Interaction and Execution consume this same assembly. Execution accepts an explicit tool selection, validated against the existing Authority action catalog; selecting tools grants no permissions.

**Tech Stack:** Existing Go tool.Registry, builtin.Workspace, Authority Gate and Agent protocol.

## Scope And Audit

- Keep default AIP execution capabilities unchanged. Nil selection uses current defaults; an explicit empty slice enables none. Task inputs keep their existing exact-file inspector.
- No tool, shell, parser, sandbox or Agent Loop rewrite. No new permission framework.
- Unknown or not-yet-integrated tools fail configuration, not midway through a task.
- Keep all existing workspace binding fields for legacy callers; AIP only supplies its own Grant-derived facts, not legacy managed-config or session policy.
- Plugin startup is not a pure factory: boot mixes source-derived Authorized, mcplaunch.Manager, cache-based read-only claims, automatic startup, registry mutation and lifecycle cleanup. Do not import it wholesale. Record the mapping and leave activation for the next bounded design.
- No install, version bump, push or product-entry cutover.

## Steps

- [x] Add failing assembly/selection tests and record red results.
- [x] Implement shared workspace assembly and remove old boot helper.
- [x] Route AIP Interaction/Execution through it and expose explicit ExecutionTools in Compose; reuse existing Authority classifications.
- [x] Test configured ls, disabled tools, selection without authority escalation, copied selections and isolated workspaces.
- [x] Run AIP regressions, boot and builtin checks, Desktop compile, vet and diff checks.
- [x] Record owner exit, plugin ownership mapping, limitations and local checkpoint.
