# AIP Final2 Closure Implementation Plan

> **For agentic workers:** Execute this plan in the isolated `aip-v1-native-integration` worktree. Preserve untracked `artifacts/` and local Python caches.

**Goal:** Ship `v1.19.5-aip-v1.20260821-final2` only after free regression, one bounded real failure-recovery replay, and verified Windows portable/rollback artifacts.

**Architecture:** No new AIP feature is added. The existing GraphRunner, Harness, evidence gate, and L1 delivery flow are validated against a clean MoE task where the frozen runtime lacks a dependency. The replay must stop at a user revision decision without consuming a second Builder attempt. A separate clean build worktree produces the CLI and Desktop artifacts.

**Tech Stack:** Go 1.26.5, Wails 2.12.0, PowerShell, pnpm, Reasonix AIP GraphRunner, Windows portable packaging.

---

### Task 1: Freeze Final2 Baseline

- [ ] Save this plan and commit it without staging `artifacts/` or `__pycache__/`.
- [ ] Record the Final2 source revision and build version `v1.19.5-aip-v1.20260821-final2`.
- [ ] Build a temporary `aip-reasonix.exe` from that revision for the real replay.

### Task 2: Free Regression Gate

- [ ] Run AIP/native, root Go, Go vet, Desktop Go, frontend, reasonix-lab, and diff checks.
- [ ] Stream Desktop Go test progress and enforce a bounded no-progress monitor.
- [ ] If a check fails, make only the necessary AIP fix, rerun the failed suite and the root Go gate, then commit the fix.

### Task 3: One Real MoE Failure-Recovery Replay

- [ ] Create a clean worktree from `08518fa447fa86f16ffc471771da27536ebda1dd` and an empty AIP/Reasonix profile.
- [ ] Run the current temporary AIP CLI with `deepseek-v4-flash`, a CNY 2 hard budget, and no prior project memory.
- [ ] Do not write or repair experiment code. Do not install `numpy`, the HOK SDK, or other dependencies.
- [ ] Accept only this recovery outcome: public redacted stdout/stderr, dependency/platform classification, `code_change_required=false`, `ask_user` or `revision-required`, exactly one Builder attempt, no research node, no second checkpoint, no `ready`, and a complete L1 delivery report.
- [ ] If the replay exposes a new AIP defect, allow one source fix and repeat all free gates; do not silently substitute a deterministic fixture for a real rerun.

#### Approved replay amendment: real HOK dependency boundary

The first clean MoE replay was stopped after two Builder attempts because
model-generated training code failed before the frozen runtime boundary was
reached.  Its evidence is retained, but it cannot validate this gate.

The replacement remains a real Reasonix run against the same clean official
HOK worktree and the same isolated managed Python runner.  It deliberately has
a much narrower user task: Reasonix must create only
`experiments/aip_hok_dependency_probe/{__init__.py,probe.py,test_probe.py,README.md}`.
`probe.py` must import `hok.common` from the official platform API at runtime;
it may not add a fallback, mutate `PYTHONPATH`, install a package, modify
official files, or write outside that directory.  The frozen commands are a
passing deterministic unit-test command followed by
`python experiments/aip_hok_dependency_probe/probe.py`.

The selected managed Python runner is known to lack the `hok` package.  This
is therefore a genuine environment dependency boundary, not a synthetic
failure or a Codex-authored test.  Reasonix alone writes the probe files;
Codex only supplies the bounded request, creates the isolated worktree and
profile, observes the run, and audits receipts.  The expected terminal path is
one Builder attempt, a public `ModuleNotFoundError`, a `dependency` assessment
with `code_change_required=false`, L1 `ask_user` or `revision-required`, no
second checkpoint, no research node, no `ready`, and an L1 delivery report.

This amendment does not claim that Final2 can already execute the full HOK
task under the request's WSL Python 3.8 requirement.  The current Host pins
ordinary Python commands to its managed Windows interpreter.  A structured
WSL runtime contract is a follow-up AIP v1.1 capability, not a hidden Final2
substitution.

### Task 4: Build And Verify Final2

- [ ] Create a clean build worktree from the frozen revision so desktop packaging metadata never dirties the integration worktree.
- [ ] Build `aip-reasonix.exe`, `reasonix-cli.exe`, and `reasonix-desktop.exe` with Go 1.26.5 and Wails 2.12.0.
- [ ] Write `D:\AI编程项目\AIP-builds\aip-v1-20260821-final2\build-manifest.json`, create the portable archive, and hash-verify every payload member.
- [ ] Zip the current `D:\AI编程项目\Reasonix-AIP-v1` installation as `Reasonix-before-final2-rollback.zip` before replacement.
- [ ] Run CLI version/help and Desktop startup smoke with isolated Reasonix state.
- [ ] Replace the daily installation only when no installed AIP process is running; never force-kill a user process.
- [ ] Update `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md` with the actual replay, revision, hashes, and known limitations, then commit the acceptance record.

### Final Acceptance

- [ ] All free checks pass.
- [ ] The real replay proves dependency/platform failure does not consume a second Builder attempt.
- [ ] No false `ready`, authority breach, frozen-task mutation, or context/hidden-test leak occurs.
- [ ] L1 separates Builder implementation from Verifier acceptance assets.
- [ ] Portable package, installed build, and rollback archive pass hash and startup validation.
