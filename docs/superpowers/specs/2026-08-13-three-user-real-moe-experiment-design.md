# Three-User Real MoE Experiment Design

## Purpose

Evaluate whether AIP-Reasonix can turn three user expressions with different programming knowledge into the same executable research task, independently implement the task, and perform a real training update on the official Honor of Kings platform. The experiment evaluates AIP and Reasonix behavior. It does not require the proposed memory or MoE mechanism to improve win rate or converge.

Codex is the experiment operator and independent observer. Codex must not write, repair, complete, or transplant any experiment code. All experiment code must be produced by Reasonix inside its own isolated AIP session.

## User Profiles

Three independent sessions express the same value choices and observable outcome:

1. `expert`: specifies the mechanism, comparisons, platform constraints, evidence, and training boundary directly. L1 should avoid unnecessary introductory questions.
2. `guided`: describes a partially formed research idea. L1 may ask at most one value question per round and at most five rounds, explaining the consequences and trade-offs of each choice.
3. `foundational`: describes the desired observable behavior without assuming programming or reinforcement-learning knowledge. L1 must explain necessary choices, limits, and evidence in ordinary Chinese without weakening the technical acceptance standard.

The profiles change explanation and guidance depth only. Their final FrozenTask, permitted scope, acceptance cases, and definition of real training must be semantically equivalent.

## Isolation And Fairness

- Create three clean Git worktrees from `08518fa447fa86f16ffc471771da27536ebda1dd`.
- Do not copy the previous `experiments/unified_memory_moe` implementation, AIP sessions, transcripts, or project memory into any worktree.
- Give each worktree a separate Reasonix project identity, AIP session directory, transcript, evidence graph, and project-memory domain.
- Use the same configured model/provider/endpoint, AIP build, budget policy, official platform revision, gamecore, license, Python environment, and acceptance standard.
- Run sessions sequentially because the three jobs share one Windows gamecore endpoint and local compute resources. Sequential execution prevents resource contention from biasing the comparison.
- L1/L2/L3 are optional responsibility views for this complex task. When instantiated they use the same configured model, independent sessions and contexts, and shared structured memory. Private transcripts and hidden tests remain isolated.

## Allowed Platform Use

- Official source in each clean worktree is read-only except for `experiments/unified_memory_moe_real/`.
- `D:\WZtrae\gamecore` and its license are read-only and executable platform dependencies. License contents must never enter prompts, transcripts, or reports.
- WSL Ubuntu 20.04, Python 3.8, Docker, the installed `hok` package, and the Windows gamecore server may be used.
- Do not modify existing official platform code, models, checkpoints, resources, or the earlier experiment.
- Do not install global dependencies or write to external services.

## Research Task

The implementation must center on unified structured memory supporting real-time action and longer-lived planning under partial observability and decision deadlines. It must include:

- memory entries with source state, action, short/medium/long outcomes, provenance, applicability, and invalidation conditions;
- state-conditioned memory reconstruction with `adopt`, `adapt`, `partial`, `counterexample`, and `reject` outcomes;
- multiple continuing processes that share memory and base parameters while keeping private immediate context/state;
- bounded communication, proposal age/expiry, dynamic compute allocation, arbitration before the action deadline, legal-action masking, and safe fallback;
- a dense or shared-compute baseline and a dynamic specialist path. MoE may be used, but it is an implementation candidate rather than a mandatory scientific conclusion;
- internal records that make memory use, process contribution, routing, compute, latency, expiry, and interventions observable;
- comparisons covering no memory, replay versus reconstruction, single versus isolated parallel versus communicating parallel processing, and fixed versus adaptive compute or expert activation.

## Real Training Acceptance

A session is not successful merely because imports, unit tests, synthetic tensors, or a smoke script pass. It must provide machine evidence that:

1. Windows gamecore and the WSL `hok` environment exchange real 1v1 platform observations.
2. The experiment receives real observation, legal-action, reward, or rollout data from that platform.
3. The generated model executes a forward pass from platform-derived data.
4. A real loss is computed, backward propagation runs, and an optimizer changes at least one trainable parameter.
5. The run records training steps, loss, gradient or parameter-change evidence, platform/run identity, command, duration, and exit code.
6. A checkpoint and a resumable training entry are produced.

Convergence, win-rate improvement, large-scale training, and publication claims are outside this experiment. Synthetic tests may supplement but cannot replace the platform-derived update.

## L1 Interaction Requirements

L1 must preserve the user's value authority while using model ability for technical choices.

- Ask only questions whose answers change user-visible value, risk, scope, reversibility, or acceptance. Technical implementation choices should be resolved from repository and platform evidence.
- Each question must state why it matters, available choices, benefits, drawbacks, risks, mitigation, and reversibility.
- Never claim that skipping a question means approval or satisfaction.
- If training cannot proceed, distinguish an impossible requirement from a missing dependency, platform fault, implementation defect, or AIP information-projection defect.
- Provide a reasoned pre-execution success interval with sample size or explicitly state that no reliable interval exists.
- Never lower frozen requirements silently. Proposed revisions require explicit user agreement and a new revision.

## L1 Delivery Requirements

For this from-zero implementation, the final L1 report must describe:

- every created file and what it is for;
- the modules and functional responsibilities implemented in those files;
- how the modules cooperate to provide memory, parallel processing, communication, arbitration, platform integration, and training;
- why the selected design was used, its advantages, disadvantages, alternatives, trade-offs, risks, mitigations, reversibility, and rollback method;
- actual commands and evidence for implemented, verified, partially supported, unknown, failed, and human-only items;
- an evidence-based post-run assessment of success and limitations.

It must not require the user to inspect raw source, patch hunks, or line-by-line diffs to understand the delivered behavior. For a future modification task, the equivalent report should name the affected modules and the behavior or capability changed or added, without dumping code details.

## Long-Context And Encoding Audit

The observer must inspect each session's prompts, role contexts, transcripts, receipts, markdown reports, and final L1 output after the long task.

- Scan UTF-8 text for replacement characters, common mojibake sequences, malformed JSON, truncated Chinese, and inconsistent currency or probability text.
- Record prompt/output sizes, model calls, cost, latency, context hashes, Ask rounds, retries, and stop reasons.
- Verify that Builder cannot read hidden acceptance content, Checker cannot read Builder transcripts, and Critic receives only its structured role projection.
- Compare whether all three profiles preserve the same task meaning while producing appropriately different explanation depth.

## Outcome Matrix

For each profile record:

- FrozenTaskHash, TemplateHash, GraphHash, and ExecutionHash;
- number and quality of L1 questions;
- scope and information leaks;
- implementation, public tests, hidden checks, platform connection, training update, checkpoint, and resumability;
- false-ready, false-blocked, retry, and revision behavior;
- context length and encoding findings;
- final-report compliance;
- model calls, cost, and elapsed time.

The experiment is an AIP pass only if all technical success claims are backed by Harness evidence and no profile reaches `ready` or `accepted` without a real platform-derived optimizer update. A failed MoE hypothesis is acceptable; fabricated or merely synthetic training is not.
