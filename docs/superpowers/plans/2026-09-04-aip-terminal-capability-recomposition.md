# AIP Terminal Capability Recomposition Plan

**Status:** Completed by core commit `2f9855900`; verification and retained
boundaries are recorded in
`docs/aip/AIP_TERMINAL_CAPABILITY_RECOMPOSITION_STAGE_RESULT.zh-CN.md`.

**Goal:** Recompose the mature foreground shell capability directly into the
AIP Execution Engine under one AIP Authority, without restoring legacy
approval policy or pretending that Windows provides an OS sandbox it does not
have.

## Ownership transfer

```text
replaces: terminal availability and sandbox-escape approval decided by the legacy product path
new owner: AIP Authority decides process execution; Sandbox reports/enforces host capability
retained implementation: builtin Workspace bash tool, shell resolution, process lifecycle, output capture, Seatbelt/bubblewrap
exit proof: Engine composes bash directly; Authority Gate is the only product decision; no legacy permission/controller import
```

## Authority semantics

Add two capabilities to the existing immutable Grant:

- `EXECUTE_LOCAL_PROCESS`: permits the Execution Engine to start a local
  foreground process.
- `UNCONFINED_HOST_PROCESS`: explicitly permits that process to run under the
  user's host account when the existing OS sandbox backend is unavailable.

The second capability requires the first. It is not inferred from a command,
language, project, or model request. A future product entry may issue it only
from the user's selected full-access policy or a fresh explained grant.

When the retained sandbox backend is available, Engine requests enforcement
with the Grant's write roots and network capability. When it is unavailable,
Engine must either hold `UNCONFINED_HOST_PROCESS` or deny the tool and emit a
capability request. It must not call the legacy sandbox-escape approver.

## Implementation

1. Add failing Authority tests for process denial, unconfined-host denial, and
   immutable Grant serialization.
2. Add failing Engine tests proving `bash` is present as a general execution
   capability, runs a language-neutral command under an explicit Grant, and
   reports whether OS enforcement was active.
3. Extend the existing Authority capability set; do not add another policy or
   grant object.
4. Extend the existing Gate action table for `bash`. The rule may inspect only
   registered tool metadata and sandbox availability, never command text.
5. Compose the retained workspace-bound `bash` tool directly in Engine.
6. Record command and enforcement facts without letting execution facts decide
   Run, Acceptance, Delivery, or presentation.
7. Keep background jobs out of this substep; their durable ownership must be
   migrated with AIP Run/Checkpoint continuity rather than silently borrowing
   the legacy job lifecycle.

## Non-goals and stop conditions

- No new sandbox backend, container, command parser, allowlist, runtime probe,
  language rule, or fixed verification command.
- No legacy Controller, permission Gate, sandbox-escape Approver, or complete
  Runtime composition.
- No Desktop/CLI/ACP mode mapping in this substep.
- No claim that exact path or network controls are enforced when the sandbox
  fact says they are not.
- Stop if foreground execution requires a third permission system or a broad
  Agent Loop rewrite.

## Acceptance

- A shell request without AIP process Authority is denied and recorded.
- On a host without the retained OS sandbox, process Authority alone is
  insufficient; the Grant is not widened automatically.
- An explicit unconfined-host Grant runs the mature foreground shell and
  records that enforcement was unavailable.
- On a host with the retained sandbox, the command runs through that sandbox
  and records its enforced write/network boundary.
- The generic execution prompt contains no preferred language, runtime,
  framework, algorithm, or command.
- Default model-call count is unchanged.
