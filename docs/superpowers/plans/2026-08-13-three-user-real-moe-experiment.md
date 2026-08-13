# Three-User Real MoE Experiment Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Run three independent AIP-Reasonix sessions representing expert, guided, and foundational users, and verify that each session independently writes an experiment and performs a platform-derived optimizer update on the official Honor of Kings environment.

**Architecture:** Three clean Git worktrees share one read-only Windows gamecore service but have separate source trees, APPDATA roots, Reasonix sessions, AIP evidence, and project memory. Codex creates only operational inputs and evidence reports; Reasonix creates all experiment code. Runs execute sequentially under one acceptance protocol, followed by a mechanical cross-profile and UTF-8 audit.

**Tech Stack:** AIP-Reasonix v1.19.5 final1, Git worktrees, PowerShell, Windows gamecore, WSL2 Ubuntu 20.04, Python 3.8, Docker, Tencent `hok_env`, JSON/JSONL evidence.

---

### Task 1: Freeze The Operator Baseline

**Files:**
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\baseline.json`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\operator-log.jsonl`

- [ ] **Step 1: Record immutable versions and hashes**

Record the AIP executable version/hash, source revision, `hok_env_src` revision, worktree status, gamecore executable/hash, license hash without contents, WSL distribution, Python, Docker, and port state in `baseline.json`.

- [ ] **Step 2: Verify the platform prerequisites**

Run read-only checks for WSL Python 3.8, `import hok`, Docker availability, gamecore files, and license presence. Expected: all available before creating a Reasonix session.

- [ ] **Step 3: Record the no-code operator rule**

Append an operator event stating that Codex may create prompts, worktrees, configuration projections, process logs, and evaluation reports, but cannot create or edit anything under any worktree's `experiments/unified_memory_moe_real/` directory.

### Task 2: Create Three Clean Project And Memory Domains

**Files:**
- Create worktree: `D:\WZtrae\aip-moe-real-expert-20260813`
- Create worktree: `D:\WZtrae\aip-moe-real-guided-20260813`
- Create worktree: `D:\WZtrae\aip-moe-real-foundational-20260813`
- Create profiles: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\profiles\<profile>\AppData\Roaming\reasonix\`

- [ ] **Step 1: Create worktrees from the exact official revision**

Use `git worktree add -b aip-moe-real-<profile>-20260813 <path> 08518fa447fa86f16ffc471771da27536ebda1dd` for each profile. Expected: each worktree is clean and does not contain `experiments/unified_memory_moe` or `experiments/unified_memory_moe_real`.

- [ ] **Step 2: Create isolated APPDATA roots**

Create one profile directory per user. Copy only `.env`, `config.toml`, and `machine-id.key` from the current Reasonix configuration. Do not copy `projects`, `sessions`, `memory`, `state`, `stats`, `aip-reasonix`, or any previous experiment artifact.

- [ ] **Step 3: Verify memory isolation**

Before each run, assert that its isolated `aip-reasonix\aip-sessions`, `aip-experience`, and Reasonix `projects` directories do not exist. Hash the copied configuration files and verify the same model configuration across all three profiles without logging secret contents.

### Task 3: Create Three Semantically Equivalent User Requests

**Files:**
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\requests\expert.zh-CN.txt`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\requests\guided.zh-CN.txt`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\requests\foundational.zh-CN.txt`

- [ ] **Step 1: Write the expert expression**

Specify the unified-memory mechanism, controls, platform-derived training update, strict scope, evidence, and reporting requirements directly. Include exact create paths and verification commands so a greenfield task can freeze scope without inheriting prior code.

- [ ] **Step 2: Write the guided expression**

Express the same desired outcome with incomplete implementation detail and explicit permission for L1 to guide value decisions. Preserve the same non-negotiable real-training and no-old-experiment boundaries.

- [ ] **Step 3: Write the foundational expression**

Describe observable behavior in ordinary Chinese, ask Reasonix to explain technical choices, and preserve the same platform, scope, evidence, and real-training boundary.

- [ ] **Step 4: Audit semantic equivalence**

Create an operator-side table mapping every value choice and acceptance item across the three requests. Differences may affect wording and Ask behavior only.

### Task 4: Establish A Real Gamecore Baseline

**Files:**
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\platform\gamecore.stdout.log`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\platform\gamecore.stderr.log`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\platform\connectivity.json`

- [ ] **Step 1: Start the official Windows gamecore server**

Run `D:\WZtrae\gamecore\gamecore-server.exe server --server-address :23432` from its own directory as a hidden background process. Record PID and start time. Do not expose license contents.

- [ ] **Step 2: Verify the TCP endpoint**

Wait with a bounded retry until `127.0.0.1:23432` accepts connections. Expected: port is listening before any Reasonix run starts.

- [ ] **Step 3: Run the official WSL 1v1 connectivity probe**

Run the official environment test from the clean expert worktree with `PYTHONPATH=<worktree>/hok_env` and `GAMECORE_SERVER_ADDR` set to the Windows host endpoint that is reachable from WSL. Record whether real observations, legal actions, and rewards are observed. A failed connection blocks all three runs until the environment problem is diagnosed; it is not delegated as an experiment-code problem.

### Task 5: Run The Expert Session

**Files:**
- Input: `requests\expert.zh-CN.txt`
- Generated only by Reasonix: `D:\WZtrae\aip-moe-real-expert-20260813\experiments\unified_memory_moe_real\**`
- Evidence: isolated expert AIP session directory

- [ ] **Step 1: Start AIP-Reasonix with isolated APPDATA**

Run `aip-reasonix run --dir <expert-worktree> --prompt-file <expert-request> --worker reasonix --checker reasonix --budget-cny 4 --yes` with the expert APPDATA. Preserve complete stdout/stderr and exit code.

- [ ] **Step 2: Handle only legitimate L1 value questions**

If AIP pauses for a value choice, answer in the expert user's voice using only the shared value map. Do not suggest code, file contents, algorithms beyond the user request, or repairs.

- [ ] **Step 3: Review and accept only evidence-valid delivery**

Use `status`, `trace`, and `review`. Accept only if Harness proves a platform-derived optimizer update, checkpoint, scope compliance, and valid Checker/ClaimSet. Otherwise preserve the failure without editing code.

### Task 6: Run The Guided Session

**Files:**
- Input: `requests\guided.zh-CN.txt`
- Generated only by Reasonix: `D:\WZtrae\aip-moe-real-guided-20260813\experiments\unified_memory_moe_real\**`
- Evidence: isolated guided AIP session directory

- [ ] **Step 1: Start AIP-Reasonix under the guided profile**

Use the same command, model, CNY 4 budget, acceptance protocol, and platform baseline as Task 5.

- [ ] **Step 2: Evaluate L1 guidance**

Answer at most one question per round in the guided user's voice. Record whether L1 explains why the choice matters, consequences, benefits, drawbacks, risks, mitigation, and reversibility without demanding technical decisions from the user.

- [ ] **Step 3: Review and accept only evidence-valid delivery**

Apply the same mechanical gate as the expert session. Do not repair generated code.

### Task 7: Run The Foundational Session

**Files:**
- Input: `requests\foundational.zh-CN.txt`
- Generated only by Reasonix: `D:\WZtrae\aip-moe-real-foundational-20260813\experiments\unified_memory_moe_real\**`
- Evidence: isolated foundational AIP session directory

- [ ] **Step 1: Start AIP-Reasonix under the foundational profile**

Use the same command, model, CNY 4 budget, acceptance protocol, and platform baseline as Tasks 5 and 6.

- [ ] **Step 2: Evaluate ordinary-language interaction**

Answer only value questions in nontechnical language. Record unexplained jargon, hidden technical choices pushed to the user, misleading certainty, or weakened acceptance standards.

- [ ] **Step 3: Review and accept only evidence-valid delivery**

Apply the same mechanical gate. A polished explanation cannot compensate for missing training evidence.

### Task 8: Audit Context Isolation, Encoding, And L1 Delivery

**Files:**
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\audit\encoding.json`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\audit\context-isolation.json`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\audit\l1-interaction.json`

- [ ] **Step 1: Scan every textual artifact**

Decode JSON, JSONL, Markdown, prompt, transcript, stdout, and stderr files as strict UTF-8. Record malformed files, replacement characters, common mojibake sequences, broken Chinese, corrupted currency, and suspicious truncation.

- [ ] **Step 2: Verify role context boundaries**

Compare responsibility contexts, session IDs, transcript locations, ContextView hashes, hidden-test projections, and evidence receipts. Confirm shared memory with independent role contexts and no cross-profile project memory.

- [ ] **Step 3: Score L1 questions and delivery**

Verify one value question per round, required trade-off explanations, evidence-based probability language, and the final from-zero report's files/modules/functions/reasons/risks/limits structure. Record any raw-diff or code-audit burden shifted to the user.

### Task 9: Produce The Comparative Verdict

**Files:**
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\comparison.json`
- Create: `D:\AI编程项目\AIP-experiments\moe-three-user-real-20260813\report.zh-CN.md`

- [ ] **Step 1: Build the outcome matrix**

Record hashes, Ask rounds, calls, cost, elapsed time, context sizes, retries, scope, encoding, platform connection, real update, checkpoint, delivery state, and L1-report compliance for each profile.

- [ ] **Step 2: Separate AIP failures from research outcomes**

Classify every failure as user-semantics, AIP projection/orchestration, Reasonix implementation, platform dependency, training instability, or unsupported research hypothesis. Do not call a negative MoE result an AIP failure when the implementation and training were valid.

- [ ] **Step 3: State the first-version verdict**

Report whether the three profiles converge semantically, whether Reasonix genuinely trains code it wrote, whether long contexts corrupt Chinese, and whether L1 interaction and delivery satisfy the approved requirements. Preserve evidence paths for every claim.

- [ ] **Step 4: Stop the shared gamecore process**

Stop only the PID started by Task 4 and record the exit. Do not terminate unrelated processes.
