# AIP Product Entry P1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship a real development `aip` command whose persistent conversations, attachments, approvals, progress, cancellation, continuation, recovery, and candidate results are owned by the Clean Core path rather than the old Controller.

**Architecture:** Move the existing composition root out of `cmd/aip`, then deepen `interaction` into the sole owner of parent-conversation history and request-to-Run correlation while leaving all work status in the existing Work and Outcome records. Add an ephemeral per-conversation execution handle in `host` for cancellation and event subscription. The CLI consumes only this AIP surface; it does not implement `control.SessionAPI` and cannot call `boot.Build`.

**Tech Stack:** Go, existing `agent.Session` message codec, existing `event.Sink`, existing `permission.Policy`, existing AIP Store/Work/Authority/Outcome modules.

---

## File Structure

- Create `internal/aip/app/compose.go`: the single importable composition root moved from `cmd/aip`.
- Create `internal/aip/app/ids.go`: production collision-resistant ID and clock implementations.
- Create `internal/aip/interaction/conversation.go`: typed conversation metadata and immutable turn/correlation records; no Run state fields.
- Create `internal/aip/interaction/store.go`: atomic conversation/session persistence built on the existing message codec and AIP-owned correlation records.
- Modify `internal/aip/interaction/provider.go`: construct from a restored session and committed pending understanding; expose snapshots only through typed persistence methods.
- Create `internal/aip/host/events.go`: AIP event envelope and broadcaster that projects existing low-level events with conversation/turn/run identity.
- Create `internal/aip/host/activity.go`: per-conversation active context, cancel, request deduplication, and per-Run execution lease.
- Create `internal/aip/host/actions.go`: answer approval, stop execution, cancel Run, continue Run, and confirm delivery through existing owners.
- Modify `internal/aip/host/host.go`: call the new collaboration modules and emit durable correlations without duplicating status.
- Modify `internal/aip/execution/engine.go`: accept a sink supplied by the Host and stream low-level execution facts while retaining the same final Result contract.
- Modify `internal/aip/state/store.go` and `internal/aip/state/outcome.go`: atomically bind initial work to request identity; persist cancellation and delivery confirmation using current owner transitions.
- Modify `internal/aip/work/transitions.go`: add explicit Work Governor cancellation transitions only.
- Modify `internal/aip/authority/gate.go`: suspend one existing `permission.Ask` action on an AIP-owned pending request and resume the same call after a correlated decision.
- Replace `cmd/aip/main.go` and reduce `cmd/aip/compose.go`: implement the development CLI and import `internal/aip/app`; remove the command-local duplicate composition.
- Add focused tests beside each module and black-box tests under `cmd/aip` and `internal/aip/e2e`.

## Task 1: Move The Composition Root

- [x] Write `internal/aip/app/compose_test.go` proving the new package builds a TurnHost from explicit providers, rejects mixed model/provider composition, and does not depend on `control`, `boot`, `recovery`, CLI, Desktop, ACP, or serve packages.
- [x] Establish the pre-change failure from the absent importable package; no separate command output receipt was retained, so the stage report must not claim a captured red run.
- [x] Move the body and options of `cmd/aip.Compose` to `internal/aip/app.Compose`; preserve behavior and add production dependency defaults only at this product root.
- [x] Add production `Clock` and ID source based on UTC time plus cryptographic randomness; tests inject deterministic implementations.
- [x] Change `cmd/aip` tests and source to import the new composition package. Delete the old command-local `ComposeOptions`, `Compose`, and `absoluteRoot` implementation after callers move.
- [x] Extend `internal/aip/e2e/dependency_test.go` so the importable app root and `cmd/aip` both exclude whole legacy product packages.
- [x] Run focused composition, command, and dependency tests; all three packages exited 0.
- [x] Commit as `Move AIP composition to the product root`.

## Task 2: Persist One Parent Conversation And Correlations

- [x] Add failing tests for save/load of conversation ID, validated message sequence, pending UnderstandingID/TurnID, monotonically committed turns, and RequestID-to-RunID correlation.
- [x] Add a crash-window test: initial Run and committed request correlation exist but the visible assistant result is absent; the same RequestID must recover the original Run and must not call the model or create another Run.
- [x] Add corruption, truncated-tail, stale-rewrite, and cross-conversation correlation tests using the existing session/event-log behavior. Secrets and tool output remain data, never persistence instructions.
- [x] Implement typed records in `interaction/conversation.go`. They may contain IDs, request hashes, message commit positions, and correlation IDs; they must not contain RunStatus, Verification, Delivery, Authority decisions, or cloned Work records.
- [x] Reuse `agent.Session` save/load and event-log mechanics through `interaction/store.go`; centralize AIP paths under the explicit state root. Do not call legacy session discovery or recovery policy.
- [x] Extend ProviderDecider construction/restoration so the model receives the single restored parent session and the current pending understanding. Reject stale replies after reload.
- [x] Change initial work publication so request correlation and initial Work records are committed together or are deterministically reconcilable before model/tool execution. A retry first looks up the committed correlation.
- [x] Run the focused conversation/correlation/crash-window/understanding tests and the complete `./internal/aip/... ./cmd/aip` suite; both exited 0.
- [x] Commit as `Persist AIP parent conversations`.

## Task 3: Stream AIP Events Without Creating Event Authority

- [x] Add failing tests that subscribe two conversations and prove events never cross; low-level `TurnDone` projects only an execution-callback fact and never completed Presentation.
- [x] Add tests for reconnect from the last committed event sequence and a slow subscriber that cannot block execution.
- [x] Implement an AIP event envelope carrying ConversationID, RequestID, TurnID, optional RunID/AttemptID, sequence, kind, and a sanitized public/detail payload.
- [x] Reuse existing `event.Sink` output from the Execution Engine. The AIP event module transports facts and projections only; it never stores or infers Run status.
- [x] Modify Engine requests to accept the Host-provided sink, fan out low-level progress, and retain current final fact collection.
- [x] Persist durable public events in the AIP state root beside conversation state; exclude private reasoning, raw tool output, and credentials. Preserve full tool facts only in existing evidence/detail records where permitted.
- [x] Run the focused event/progress/subscriber/TurnDone tests and the complete `./internal/aip/... ./cmd/aip` suite; both exited 0.
- [x] Commit as `Stream AIP-owned product events`.

## Task 4: Add Per-Conversation Activity, Cancellation, And Safe Recovery

- [x] Add failing tests for two independent conversations executing concurrently; no global mutex may serialize provider calls.
- [x] Add same-Run duplicate continuation and duplicate RequestID tests; exactly one acquires execution ownership and no second Attempt appears.
- [x] Add a two-process-style recovery test: an active owner holds the Run lease, a second Host scans recovery, and the live Run remains running. After lease release that same stale running Run becomes blocked once.
- [x] Add cancellation tests using an actual managed command: stop prevents new tool dispatch, cancels the provider/tool context, persists an interrupted Attempt and blocked Run, and retains uncertain external-effect facts when termination cannot be confirmed.
- [x] Implement activity handles containing only context cancellation, event subscriptions, and request state. They must not cache authoritative work status.
- [x] Reuse existing lease mechanics for one execution owner per Run. Recovery sequence is non-blocking acquire, reload, classify stale, publish interruption, release; skipped leases are not errors.
- [x] Add Work Governor cancellation transitions and Store atomic publication for explicit whole-Run cancellation. Do not map an execution error or a UI close into cancellation.
- [x] Run `go test ./internal/aip/host ./internal/aip/state ./internal/aip/work ./internal/aip/e2e -run 'Parallel|Duplicate|Cancel|Recover|Lease' -count=1` and the race detector for these packages where supported. Focused and complete AIP suites passed; this Windows Go environment reports `-race requires cgo`.
- [x] Commit as `Own AIP activity cancellation and recovery` (`857ca2dfa`).

## Task 5: Reconnect Existing Approval Semantics

- [x] Add failing end-to-end tests for a policy `ask`: one pending card, a correlated allow resumes the same tool call without a second model turn, deny returns a tool denial, cancellation releases the waiter, and stale/cross-conversation replies fail.
- [x] Add tests proving explicit `deny` and missing capabilities cannot be approved; one action approval does not widen Grant capabilities or persist into a resumed process.
- [x] Extract the waiting/decision mechanism from existing approval code if it is mixed with Controller. Keep `permission.Policy` as the only rule evaluator.
- [x] Make the AIP Authority owner persist only the pending request correlation needed for the current action. On process restart, discard one-time approval and recreate the action request when explicitly continuing.
- [x] Emit public approval events and connect Host action methods. Do not add a second permission setting or change standard profiles.
- [x] Run `go test ./internal/permission ./internal/aip/authority ./internal/aip/host ./internal/aip/e2e -run 'Approval|Ask|Deny|Capability' -count=1` and the complete `./internal/aip/... ./cmd/aip` suite; both exited 0.
- [x] Commit as `Connect approvals to AIP authority` (`f65c85c2d`).

## Task 6: Build A Real Development CLI

- [x] Add black-box failing tests that compile `cmd/aip`, launch it twice against a local scripted HTTP provider, and drive newline-delimited JSON or stable subcommands for: create/open conversation, submit text and exact attachments, confirm understanding, subscribe to progress, answer approval, stop, continue, list status, show candidate, and read history.
- [x] Add black-box tests for a normal chat with exactly one provider request and no Run files, a Word attachment inspected before Run, a task that modifies a candidate, process restart and continuation, and two concurrent conversations.
- [x] Replace the help-only command with the minimal stable CLI. Required roots and config are explicit flags or AIP environment settings; no fallback to old home directories, boot.Build, Controller, or legacy session commands.
- [x] Make output concise by default and expose technical details separately. Do not print private reasoning or serialize raw internal records as the normal answer.
- [x] Keep `help` and `version`; report source revision/build identity in version output. Do not claim this development CLI replaced the installed desktop application.
- [x] Run the compiled binary tests against the scripted local provider and inspect their persisted state/candidate files.
- [x] Commit as `Make the AIP development command usable` (`0d74b360e`).

## Task 7: P1 Regression And Independent Review

- [x] Run all new P1 behavioral tests at least three times where concurrency is involved.
- [x] Run `go test ./internal/permission ./internal/aip/... ./cmd/aip -count=1`, `go vet ./...`, and `git diff --check`.
- [x] Run `go test -p 2 ./... -count=1 -json` and preserve the complete receipt. Do not suppress known Windows symlink/SSH failures or reclassify new failures as pre-existing without targeted reproduction.
- [x] Compare production dependencies and diff. Record added/deleted production lines, default model call changes, replaced hot paths, and still-unmigrated paths.
- [x] Ask an independent reviewer to inspect ownership, crash windows, cancellation, approval correlation, event privacy, and absence of whole Controller wrapping. Fix concrete P1/P2 findings through the owning module and rerun the relevant red-green tests. Final review found no remaining reproducible P1 blocker.
- [x] Write `docs/aip/AIP_PRODUCT_ENTRY_P1_STAGE_RESULT.zh-CN.md` with exact evidence and limitations.
- [x] Commit the verified P1 result as `496a9aa3e`. The unchanged full-suite
  exceptions are the documented Windows symlink-privilege cases and the local
  OpenSSH `ssh -G included-box` environment case; focused AIP tests and
  `go vet ./...` passed.
