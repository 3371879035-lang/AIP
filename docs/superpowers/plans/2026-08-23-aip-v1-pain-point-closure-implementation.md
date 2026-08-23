# AIP v1 pain-point closure implementation plan

> Execute in `aip-v1-native-integration`. Preserve the dirty integration work,
> untracked experiment evidence, and historical branches. Do not add deferred
> features from the companion design.

**Goal:** Finish Reasonix-AIP v1 as one native application by closing the
remaining user-understanding, dynamic method execution, task-memory,
failure-recovery, packaging, and real-task evidence gaps.

**Architecture:** Reasonix owns the parent conversation; GraphRunner owns the
programming workflow; role sessions perform bounded intelligent work; current
task evidence connects them; Harness owns facts; L1 delivers the result.

**Toolchain:** Go 1.26.5, Wails 2.12.0, pnpm, PowerShell, Reasonix model adapters,
GraphRunner, EvidenceGraph, and the existing isolated runtime.

---

### Task 1: Characterize and checkpoint the native-fusion migration

- [ ] Run focused adapter/native/runtime/control tests against the current
      dirty tree and record the baseline.
- [ ] Complete the in-progress RoleSessionRunner, AuthorityEnvelope,
      MethodScopeProposal, metadata-only inspection, normal Turn lifecycle,
      and loopback-runtime changes without restoring deleted bootstrap paths.
- [ ] Add regression tests for captured noncanonical Aligner output, failed
      structured repair, directory-level authority, forbidden roots, and one
      production factory path.
- [ ] Commit only the coherent native-fusion change after focused tests pass.

### Task 2: Make L1 understanding calibration a production turn behavior

- [ ] Add a typed understanding publication containing behavior, boundaries,
      observable outcome, unresolved value questions, and evidence references.
- [ ] Render it through the parent Reasonix session before execution. Require a
      reply only when the Host classifies confirmation as material; otherwise
      preserve a concise nonblocking receipt.
- [ ] Verify `concise`, `guided`, and `foundational` vary explanation only and
      produce identical frozen semantics for equivalent choices.
- [ ] Verify technical file or command selection is delegated to L2 inside an
      approved directory rather than asked of the user.

### Task 3: Execute L2's task-specific MethodGraph

- [ ] Write failing tests showing two dependent L3 work packages produce two
      node receipts, execute in order, and contribute to one cumulative
      candidate within one Builder attempt.
- [ ] Extend MethodGraph compilation and ExecutorRegistry so approved L3 work
      packages become real graph work. Keep read-only packages parallel and
      write packages serial.
- [ ] Bind every work receipt to `MethodPlanHash`, revision, ContextView hash,
      tools, artifact, and verification reference.
- [ ] Preserve the direct A0 path and prove it does not invoke unnecessary L2
      or Critic sessions.

### Task 4: Connect current-task evidence memory and recovery gates

- [ ] Assemble every fresh role ContextView from typed current-run evidence,
      not another role's transcript or a stale prompt string.
- [ ] Add leak tests for hidden acceptance, Builder transcript, private
      reasoning, archived experience, and expired Burst packets.
- [ ] Ensure every failed attempt publishes both redacted output streams,
      runtime facts, candidate lifecycle, and evidence IDs before arbitration.
- [ ] Reject same-method retries without a changed candidate, evidence set, or
      material MethodDelta; allow bounded read-only diagnosis without consuming
      a Builder attempt.

### Task 5: Complete honest L1 delivery

- [ ] Route every success, failure, timeout, budget stop, and user block through
      one FinalizeRun path in the parent session.
- [ ] Validate ClaimSet evidence mechanically before rendering.
- [ ] Test new-project file/module/function summaries and existing-project
      module/behavior summaries, including reasons, tradeoffs, risks, rollback,
      real verification, and unknowns.
- [ ] Ensure L1 never overrides Harness or Checker and never presents Verifier
      assets as Builder implementation.

### Task 6: Free regression and repair loop

- [ ] Run focused tests after each task, then run:

```powershell
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./... -count=1 -timeout 25m
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' vet ./...
Push-Location desktop
& 'D:\AI编程项目\.toolchains\go1.26.5\go\bin\go.exe' test ./... -p 1 -count=1 -timeout 30m
Pop-Location
Push-Location desktop/frontend
pnpm test:all
pnpm build
Pop-Location
Push-Location 'D:\AI编程项目\reasonix-lab'
node scripts/check-all.mjs
Pop-Location
git diff --check
```

- [ ] Run long suites with visible package/test progress and a bounded
      no-progress monitor. Diagnose and fix failures; do not record timeouts as
      passes.

### Task 7: Package and validate the application

- [ ] Build CLI and Desktop from one frozen clean revision with the bundled Go
      and Wails toolchains.
- [ ] Generate a manifest containing source revision, tool versions, sizes,
      SHA-256 values, and verification results.
- [ ] Produce and hash-check a Windows portable archive and rollback archive.
- [ ] Smoke-test CLI help/version, one isolated AIP task, and Desktop startup
      with empty Reasonix state.

### Task 8: Controlled real-task closure

- [ ] Freeze one complex real-model task, baseline, budget, expected user
      interaction, and stop conditions before spending.
- [ ] Use the packaged production path and an empty profile. Codex observes and
      audits but does not write the task's implementation code.
- [ ] Confirm the run reaches real L2/L3 work and Harness evidence, preserves
      role isolation, changes method after a recoverable failure or stops
      honestly, and produces the required L1 interaction and delivery.
- [ ] Fix any demonstrated AIP defect, rerun free gates, rebuild, and repeat the
      bounded real task when evidence permits.
- [ ] Update `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md` with only observed
      capabilities, limitations, run IDs, costs, hashes, and package paths.

### Final gate

- [ ] One Reasonix-AIP production factory and state path.
- [ ] Real L2 work packages execute; simple tasks retain a short path.
- [ ] Shared task evidence and isolated role contexts are mechanically proven.
- [ ] Same failed method cannot silently repeat.
- [ ] No false `ready`, authority escalation, frozen mutation, or private/hidden
      context leak.
- [ ] All free gates, package hashes, startup smokes, and the controlled real
      task refer to the same release revision.
