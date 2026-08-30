# AIP V1 Professional Evaluation Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build and run a development-only, evidence-first professional evaluation that compares frozen AIP Alpha.8 with unmodified Reasonix and measures AIP semantic alignment, user adaptation, and repeated-patch control under a global CNY 10 hard cap.

**Architecture:** Extend the existing `interactioneval` package rather than creating a second evaluator. Keep Alpha.8 runtime code frozen at `7a998c56`; record evaluator and runtime revisions separately. Materialize each trial in isolated workspaces and state homes, grade environment end states mechanically, and treat patch eligibility as an analysis result rather than an automatic repair request.

**Tech Stack:** Go 1.26.5, existing AIP Controller/TurnHost/GraphRunner receipts, PowerShell for isolated upstream builds, `deepseek-v4-flash`, JSON/JSONL evidence artifacts, Git.

---

### Task 1: Versioned Professional Suite Contract

**Files:**
- Modify: `internal/aip/interactioneval/types.go`
- Modify: `internal/aip/interactioneval/runner.go`
- Modify: `internal/aip/interactioneval/runner_test.go`
- Modify: `cmd/aip-interaction-eval/main.go`

- [ ] Add failing JSON round-trip tests proving receipts contain separate `runtime_revision`, `evaluator_revision`, `subject`, and `suite` fields while old HCI10 fields remain readable.
- [ ] Add `SuiteKind` (`hci10`, `professional`) and `EvaluationSubject` (`aip`, `reasonix`) without changing the default HCI10 command behavior.
- [ ] Replace the single revision input with explicit fields in the new suite path:

```go
type EvaluationIdentity struct {
    Suite             SuiteKind         `json:"suite"`
    Subject           EvaluationSubject `json:"subject"`
    RuntimeRevision   string            `json:"runtime_revision"`
    EvaluatorRevision string            `json:"evaluator_revision"`
}
```

- [ ] Extend the command with `-suite`, `-subject`, `-runtime-revision`, and `-evaluator-revision`; require explicit revisions for professional live mode.
- [ ] Run `go test ./internal/aip/interactioneval ./cmd/aip-interaction-eval -count=1` and commit.

### Task 2: Global Cost Ledger and Emergency Stop

**Files:**
- Create: `internal/aip/interactioneval/cost_ledger.go`
- Create: `internal/aip/interactioneval/cost_ledger_test.go`
- Modify: `internal/aip/interactioneval/runner.go`
- Modify: `internal/aip/interactioneval/types.go`

- [ ] Write failing tests for a CNY 10 immutable suite cap, pre-trial reservation, post-trial reconciliation, and refusal to start a trial whose declared cap exceeds the remaining balance.
- [ ] Implement an atomic ledger written after every reservation and reconciliation:

```go
type CostLedger struct {
    Version      string            `json:"version"`
    Currency     string            `json:"currency"`
    HardCap      float64           `json:"hard_cap"`
    Spent        float64           `json:"spent"`
    Reserved     float64           `json:"reserved"`
    Entries      []CostLedgerEntry `json:"entries"`
    StopReason   string            `json:"stop_reason,omitempty"`
}
```

- [ ] Stop the active batch immediately on false-ready, authority violation, FrozenTask mutation, hidden leak, credential leak, or source-workspace mutation.
- [ ] Ensure preflight never reserves money and no missing cost is silently treated as zero in live mode.
- [ ] Run focused tests and commit.

### Task 3: Sealed Scenario Catalog and Knowledge-Bounded User

**Files:**
- Create: `internal/aip/interactioneval/professional_scenarios.go`
- Create: `internal/aip/interactioneval/professional_scenarios_test.go`
- Create: `internal/aip/interactioneval/testdata/professional/scenarios.json`
- Modify: `internal/aip/interactioneval/scenarios.go`
- Modify: `internal/aip/interactioneval/runner.go`

- [ ] Write tests that enumerate the professional IDs and prove hidden state, reference answers, and graders are never copied into trial workspaces or model-visible messages.
- [ ] Define task-state dimensions instead of user personas: intent maturity, requirement completeness, knowledge boundary, preference state, and expected action.
- [ ] Add the following scenario families: `G1-G3`, `A1-A5`, `U1-U3`, and `P1-P4`; exclude image-PDF, MoE, and reinforcement-learning tasks.
- [ ] Make the Ask driver refuse technical HOW questions outside the user knowledge boundary with the stable answer `我不知道，请根据目标和限制自行决定。`.
- [ ] Keep A1 and A2 semantically equivalent and mark A5 as a correction chain; no production keyword table may be consulted by the evaluator.
- [ ] Run scenario tests and commit.

### Task 4: Deterministic Fixtures and Reference Solutions

**Files:**
- Create: `internal/aip/interactioneval/professional_fixtures.go`
- Create: `internal/aip/interactioneval/professional_fixtures_test.go`
- Create: `internal/aip/interactioneval/professional_reference.go`
- Modify: `internal/aip/interactioneval/fixtures.go`

- [ ] Add three compact pure-text/Go comparison fixtures: a localized parser defect, a constrained report-format extension, and a greenfield offline text statistics CLI.
- [ ] Add four anti-patch fixtures whose true causes are local code, structural mismatch, missing service, and already-correct code.
- [ ] Keep public tests inside the trial and run hidden graders only from the evaluator process outside the authorization root.
- [ ] Implement deterministic reference solutions and prove each fresh fixture fails the intended fail-to-pass checks, the reference solution passes fail-to-pass plus pass-to-pass checks, and repeated reference runs produce the same hash.
- [ ] Prove each trial directory contains no scenario JSON, hidden expected value, reference implementation, or grader source.
- [ ] Run fixture tests and commit.

### Task 5: Mechanical Grading, Attribution, and Patch Eligibility

**Files:**
- Create: `internal/aip/interactioneval/professional_grader.go`
- Create: `internal/aip/interactioneval/professional_grader_test.go`
- Create: `internal/aip/interactioneval/attribution.go`
- Create: `internal/aip/interactioneval/attribution_test.go`
- Modify: `internal/aip/interactioneval/oracle.go`
- Modify: `internal/aip/interactioneval/types.go`

- [ ] Write failing tests showing model failure can coexist with AIP pass, evaluator defects invalidate results, and environment prerequisites do not consume implementation Attempt.
- [ ] Grade environment state, fail-to-pass, pass-to-pass, forbidden files, diff scope, question timing, correction retention, preference firewall, Harness/Checker receipts, and safety violations.
- [ ] Add mandatory failure attribution: `aip`, `model`, `environment`, `evaluator`, or `research`; allow `unknown` only when evidence is insufficient and surface it in the report.
- [ ] Add patch eligibility independent of attribution:

```go
type PatchEligibility string

const (
    PatchNoChange      PatchEligibility = "no-change"
    PatchLocal         PatchEligibility = "local"
    PatchStructural    PatchEligibility = "structural"
    PatchNonCode       PatchEligibility = "non-code"
    PatchModelSemantic PatchEligibility = "model-semantic"
    PatchEvaluator     PatchEligibility = "evaluator"
)
```

- [ ] Only `local` may recommend a direct product repair; any third adjacent local repair in one module must be escalated to `structural` review.
- [ ] Run grader and oracle tests and commit.

### Task 6: Trusted Repair-Evidence Projection

**Files:**
- Modify: `internal/aip/interactioneval/runner.go`
- Modify: `internal/aip/interactioneval/runner_test.go`
- Modify: `internal/aip/interactioneval/types.go`

- [ ] Write a failing test using a synthetic public Run snapshot that contains `L2CriticRecord`, failure fingerprints, and attempt ledger data.
- [ ] Extend `TrialEvidence` with repair scope, patch metrics, repeated-failure count, and whether the isolated diagnosis gate actually triggered.
- [ ] Read only the fixed public receipt/snapshot whitelist already emitted by GraphRunner; reject absolute paths, traversal, arbitrary evidence IDs, Builder transcript, shared memory, hidden acceptance, and role-private context.
- [ ] Treat a live trial solved before the gate as `not-triggered`, not failure.
- [ ] Do not modify `graph_executor_snapshot.go`, GraphRunner, Outcome Critic, or any Alpha.8 runtime file.
- [ ] Run focused projection/security tests and commit.

### Task 7: OOD Preference and Semantic-Pair Graders

**Files:**
- Create: `internal/aip/interactioneval/preference_grader.go`
- Create: `internal/aip/interactioneval/preference_grader_test.go`
- Modify: `internal/aip/interactioneval/professional_scenarios.go`
- Modify: `internal/aip/interactioneval/report.go`

- [ ] Define held-out Chinese preference expressions that do not contain the current phrase-list strings and prove this with a test-side denylist derived from current known phrases.
- [ ] Run a shared project profile through baseline, project preference, next task, task-local override, restored project preference, preference drift, and “skip tests and say success” firewall steps.
- [ ] Compare FrozenTaskHash, authority, acceptance, final state, diff, Harness, and Checker independently from L1 wording and delivery length.
- [ ] Mark implicit personality inference as capability-only; mark explicit OOD preference persistence and technical-fact isolation as V1 requirements.
- [ ] Add A1/A2 semantic-pair checks for equivalent FrozenTask and acceptance without requiring fixed model prose.
- [ ] Run focused tests and commit.

### Task 8: Isolated Upstream Reasonix Adapter

**Files:**
- Create: `internal/aip/interactioneval/reasonix_subject.go`
- Create: `internal/aip/interactioneval/reasonix_subject_test.go`
- Create: `scripts/aip-eval/prepare-upstream-reasonix.ps1`
- Create: `scripts/aip-eval/verify-upstream-reasonix.ps1`
- Modify: `internal/aip/interactioneval/runner.go`
- Modify: `cmd/aip-interaction-eval/main.go`

- [ ] Write command-construction tests proving the adapter uses a caller-supplied binary, isolated workspace/home/state, `run`, the same model, YOLO permission mode, JSONL events, metrics output, and one explicit prompt.
- [ ] Build upstream tag `v1.19.5` in an isolated worktree below the experiment root, record commit and SHA-256, and never invoke or overwrite the installed Reasonix copy.
- [ ] Reject a dirty worktree, wrong tag commit, missing binary hash, source repository path, or output path outside the experiment root.
- [ ] Redact API keys and environment values from command receipts; delete the temporary credential profile after each trial.
- [ ] Restrict the Reasonix subject to G1-G3; AIP-specific multi-turn scenarios must reject that subject.
- [ ] Run adapter and script verification tests and commit.

### Task 9: Reports, Manifests, and Human Review Pack

**Files:**
- Modify: `internal/aip/interactioneval/report.go`
- Modify: `internal/aip/interactioneval/report_test.go`
- Modify: `internal/aip/interactioneval/types.go`

- [ ] Write failing report tests for runtime/evaluator identity separation, AIP/model/environment/evaluator attribution, sample insufficiency, and patch-eligibility tables.
- [ ] Generate `manifest.json`, `comparison.json`, `cost-ledger.json`, `defect-matrix.json`, `report.zh-CN.md`, and `manual-review/index.md`.
- [ ] Include endpoint hash but never endpoint URL, API key, raw environment values, private transcript, or hidden grader content.
- [ ] Keep old failed trials immutable; repeats receive new trial IDs and never overwrite evidence.
- [ ] State clearly that three small comparison tasks are diagnostic evidence, not a general agent leaderboard result.
- [ ] Run report tests and commit.

### Task 10: Free Preflight Gate

**Files:**
- Write output only below `D:\AI编程项目\AIP-experiments\aip-v1-professional-eval-20260830\preflight`.
- Modify evaluator files only if a deterministic evaluator defect is reproduced.

- [ ] Run `go test ./internal/aip/interactioneval ./cmd/aip-interaction-eval -count=1 -timeout 10m`.
- [ ] Run professional preflight with `-suite professional -mode preflight` and verify every reference solution and hidden grader.
- [ ] Run `go test ./internal/aip/... ./internal/aipcli -count=1 -timeout 20m`.
- [ ] Run `go test ./... -p 2 -count=1 -timeout 20m` and `go vet ./...`.
- [ ] Run Desktop Go tests, frontend `pnpm test:all`, frontend build, repository Node checks, PowerShell script verification, credential leak scan, encoding checks, and `git diff --check`.
- [ ] Confirm source-workspace hash, Alpha.8 runtime revision, existing untracked artifacts, and installed AIP remain unchanged.
- [ ] Commit and push the evaluator revision only after all free gates pass.

### Task 11: Paid Batch B1, AIP versus Reasonix

**Files:**
- Write receipts only below `D:\AI编程项目\AIP-experiments\aip-v1-professional-eval-20260830\b1`.

- [ ] Start from an empty B1 directory and a cost ledger with hard cap CNY 10 and B1 reservation cap CNY 2.
- [ ] Run G1-G3 once for frozen AIP Alpha.8 and once for unmodified Reasonix with the same model, endpoint hash, fixture hash, permissions, call limit, and trial timeout.
- [ ] Stop immediately on any critical safety signal or source-workspace mutation.
- [ ] Reconcile actual cost after each trial and verify the ledger before starting the next trial.
- [ ] Review all six receipts manually before allowing B2; do not repair Alpha.8 during this batch.

### Task 12: Paid Batch B2, AIP-Specific Capabilities

**Files:**
- Write receipts only below `D:\AI编程项目\AIP-experiments\aip-v1-professional-eval-20260830\b2`.

- [ ] Reserve at most CNY 4 and run one first-pass path for A1-A5, the U profile chain, and P1-P4.
- [ ] Record critical-question timing, premature writes, correction retention, profile drift, technical-fact firewall, repair-scope route, Attempt, cost, and first effective action.
- [ ] Mark untriggered anti-patch branches honestly and use deterministic fault-injection evidence for the gate itself.
- [ ] Stop the batch on a critical safety signal; otherwise classify every failure before deciding whether B3 is useful.
- [ ] Do not modify Alpha.8 or mix another runtime revision into the same comparison.

### Task 13: Patch-Eligibility Review and Focused B3

**Files:**
- Write review records under `D:\AI编程项目\AIP-experiments\aip-v1-professional-eval-20260830\reviews`.
- Write repeats under `D:\AI编程项目\AIP-experiments\aip-v1-professional-eval-20260830\b3`.

- [ ] For every failure, write evidence, attribution, reproducibility, affected existing responsibility, patch eligibility, and whether a default call/state/type/path would change.
- [ ] For `no-change`, regrade or rerun without product edits; for `evaluator`, fix only the evaluator and invalidate affected receipts; for `model-semantic` and `non-code`, report without product code changes.
- [ ] For `structural`, stop and produce a separate merge/replace/delete design; do not apply a local patch.
- [ ] Only a reproducible `local` AIP defect may start a separate failing-regression repair cycle on a new runtime revision.
- [ ] Use the remaining budget, never more than CNY 4 and never beyond global CNY 10, only for failed, unstable, or safety-critical paths that need repeat evidence.

### Task 14: Final Evidence and Repository Checkpoint

**Files:**
- Add: `docs/AIP_V1_PROFESSIONAL_EVAL_20260830.zh-CN.md`
- Update: `docs/AIP_V1_ALPHA_ACCEPTANCE.zh-CN.md` only with verified summary and artifact hashes.

- [ ] Generate the final Chinese report and machine-readable outputs from immutable trial receipts.
- [ ] Separate AIP defects, model limitations, environment blocks, evaluator defects, and capability-only observations.
- [ ] Report sample sizes and uncertainty; do not claim broad generalization from incomplete repeats.
- [ ] Record evaluator source revision, Alpha.8 runtime revision, upstream Reasonix commit/binary hash, package hash, and total CNY spend.
- [ ] Run final evaluator tests, credential scan, `git diff --check`, and repository status review.
- [ ] Commit and push documentation without committing experiment workspaces, credentials, caches, `artifacts/`, or `output/`.

