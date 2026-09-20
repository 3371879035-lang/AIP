# AIP Product Entry P3-P5 Implementation Plan

> **Scope:** Replace the remaining local, ACP, Remote, and installed product
> entry points with the AIP product runtime. Reuse mature execution
> capabilities, but do not wrap or preserve the legacy Controller as a product
> owner.

**Goal:** Make every user-visible AIP interaction enter one AIP Host exactly
once, keep Run/Attempt/Authority/Evidence/Acceptance/Delivery under their
existing AIP owners, preserve independent conversations and parallel Runs, and
ship one reproducible Windows candidate whose Desktop shortcut and `aip`
command use that same runtime.

**Architecture:** The importable AIP composition root creates a `TurnHost`.
Shells keep only transport/view state: conversation identity, workspace,
selected model/resources, selected Authority profile, attachment references,
and event cursor. They call typed AIP actions and project AIP receipts/events.
They do not own task state and do not implement a Controller-shaped adapter.
Reasonix-origin model, context, loop, tool, terminal, plugin, and sandbox code
continues only as implementation inside `internal/aip/execution` and related
capability packages.

**Non-goals:** Do not replace the sandbox, add a permission framework, add
language/runtime rules, preserve legacy product commands merely for parity,
rename UI as a substitute for ownership, publish before all phase gates pass,
or route AIP through `boot.Build`, `control.Controller`, or `SessionAPI`.

## Frozen Invariants

- Each top-level user input is correlated to exactly one AIP conversation turn.
- A shell may cache a receipt for rendering, but authoritative Run, Attempt,
  Authority, Verification, Delivery, and recovery state remains in AIP owners.
- Model switching recomposes execution capability; it does not migrate or
  reinterpret task state through a legacy session.
- Attachments explicitly supplied by the user become AIP inputs. No hidden
  evidence path gate may override that product decision.
- Two conversations may execute concurrently. Only the existing same-workspace
  Delivery apply lease serializes source mutation.
- Goal is continuing user intent, not a second lifecycle, permission source, or
  success state.
- Internal owner names and low-level failure codes appear only in technical
  detail, never as the default user response.
- Every new production abstraction must name the legacy production
  responsibility it replaces. If it only wraps a still-active legacy owner,
  stop and redesign.

## P3: Local CLI/TUI/Desktop Cutover

### Task 1: Freeze P2 And Establish Failing Shell Contracts

**Files:**
- Create: `internal/aip/product/session_test.go`
- Create: `internal/cli/aip_product_entry_test.go`
- Create: `desktop/aip_product_entry_test.go`
- Modify: `internal/aip/e2e/dependency_test.go`

- [ ] Record P2 revision, review receipt, full per-package evidence, and known
  environment-only failures.
- [ ] Add a failing contract proving the product session owns no Run state and
  calls one Host action for one submitted turn.
- [ ] Add a failing CLI test proving `run` no longer constructs
  `control.Controller`, calls `boot.Build`, or writes legacy session state.
- [ ] Add a failing Desktop test proving a local tab no longer stores
  `control.SessionAPI` and two tabs can execute independently.
- [ ] Add failing behavior tests for explicit attachments, understanding
  confirmation/correction, same-Run continuation, approval, stop, candidate
  delivery, and concise presentation.
- [ ] Add a source dependency gate covering only product-entry files; low-level
  reused implementation may retain source-compatible names.

### Task 2: Add The Thin AIP Product Session

**Files:**
- Create: `internal/aip/product/session.go`
- Create: `internal/aip/product/session_test.go`
- Modify: `internal/aip/app/compose.go`
- Modify: `internal/aip/host/inspect.go`

- [ ] Compose or receive one `TurnHost`; do not import `control`, `boot`, old
  task/goal/delivery policy, or old session persistence.
- [ ] Keep only shell identity/configuration and an event cursor. Derive status
  from Host inspection and receipts, not a mirrored state machine.
- [ ] Expose typed actions for submit, confirm/correct, continue, stop, cancel,
  approval, inspect, history, candidate inspection, and Delivery apply.
- [ ] Correlate request IDs and reject replay with changed input.
- [ ] Support independent sessions over one Host and safe Host recomposition for
  a model change while preserving the same persisted AIP conversation.

**Responsibility replaced:** caller-specific request correlation, direct Host
plumbing, and legacy Controller session ownership. It does not replace any AIP
owner.

### Task 3: Migrate The Headless CLI

**Files:**
- Create: `internal/cli/aip_runtime.go`
- Modify: `internal/cli/cli.go`
- Modify: `internal/cli/run_output.go`
- Modify: relevant CLI tests

- [x] Resolve the existing model configuration into `aip/app.Compose` without
  `boot.Build`.
- [x] Map CLI permission flags once to the existing AIP Authority profiles;
  reject unsupported legacy combinations instead of inventing another policy.
- [x] Submit one AIP turn, stream correlated AIP events, handle one actionable
  approval/blocker, and render the final AIP Presentation.
- [x] Replace legacy session resume/copy with AIP conversation and Run
  continuation. Read-only import of old visible transcript may remain outside
  the production resume path.
- [x] Preserve text/JSON/JSONL outputs using AIP receipts and events; remove
  completion inference from process exit or Worker text.
- [x] Delete the old headless `ctrl.Run` production branch after behavior tests
  pass.

### Task 4: Replace The Interactive TUI Product Runtime

**Files:**
- Create: `internal/cli/aip_tui.go`
- Modify: `internal/cli/cli.go`
- Modify or delete legacy-only paths in `internal/cli/chat_tui.go`
- Modify: relevant TUI tests

- [x] Drive the transcript, progress, approvals, stop/continue, and Delivery
  actions from AIP history/events/receipts.
- [x] Keep mature terminal rendering and input editing as UI capability, but
  remove the `control.SessionAPI` product dependency.
- [x] Recompose providers on model/effort changes without carrying a legacy
  Controller transcript or permission state.
- [x] Treat Plan and Goal as AIP interaction intent/configuration; they cannot
  own execution, success, recovery, or permission.
- [x] Remove or move legacy product commands that require old Controller
  semantics. Retain low-level terminal/plugin capability only through AIP
  execution.

**Responsibility replaced:** the legacy interactive Controller lifecycle and
its product-level command/approval/session state.

### Task 5: Replace Desktop Local Tab Ownership

**Files:**
- Modify: `desktop/tabs.go`
- Modify: `desktop/app.go`
- Modify: `desktop/session_prompt.go`
- Create: `desktop/aip_session.go`
- Create/modify: Desktop product-entry tests

- [x] Replace the shipped Desktop tab owner with an AIP product session plus view-only
  state. A tab must not retain both runtimes.
- [x] Build tabs through `aip/app.Compose`; remove local `boot.Build` and
  Controller rebuild paths from the production branch.
- [x] Route submit, attachment submit, confirmation/correction,
  Goal first turn, continue, stop/cancel, approval, and Delivery actions to AIP.
- [x] Register explicit attachments as AIP inputs before exploration/execution;
  preserve `READ_LOCAL`, disclosure, and network as distinct capabilities.
- [x] Subscribe each tab to its own conversation events so multiple tabs can
  run concurrently.
- [x] Recompose execution capability on model/resource changes without
  replacing the AIP conversation or restoring legacy authority.

### Task 6: Replace Desktop Presentation And Product Controls

**Files:**
- Modify: Desktop view models and frontend bindings confirmed by tests
- Modify: `desktop/frontend/src/**` only where the AIP contract requires it
- Modify: presentation tests/screenshots

- [x] Render AIP Run, Verification, and Delivery as independent axes.
- [x] Show ordinary-language status/action by default; place owner names,
  stderr, commands, and low-level codes under technical detail.
- [x] Make permission controls select the single AIP Authority profile rather
  than mutate old Controller approval/sandbox state.
- [x] Make Plan/Goal/model/resource controls configure AIP interaction or
  execution capability, not parallel product state.
- [x] Remove buttons whose only meaning belongs to the retired Reasonix product
  lifecycle, while retaining useful low-level capabilities through AIP.

### Task 7: P3 Exit Audit And Verification

- [x] Prove the shipped CLI/TUI/Desktop local paths contain no `boot.Build`,
  `control.Controller`, `control.SessionAPI`, `RunTurn`, `SubmitDisplay`, or
  legacy completion/delivery policy.
- [x] Run focused AIP, CLI, Desktop, frontend, and anti-shell E2E suites.
- [ ] Run independent review and resolve every correctness finding with a
  failing test first.
- [x] Record production additions/deletions, removed hot paths, default model
  call changes, remaining owners, and exact evidence in a P3 stage report.
- [ ] Commit P3 before ACP/Remote work. Do not install or publish yet.

## P4: ACP And Remote Cutover

### Task 8: Migrate ACP And Remote Sessions

- [ ] Add failing ACP and Remote E2E tests for one-turn admission, attachment
  inputs, approval, stop/resume, partial verification, Delivery, and restart.
- [ ] Replace ACP `ctrl.RunTurn` and Remote old-session submit/resume paths with
  the same importable AIP product session.
- [ ] Preserve transport authentication, SSH, file transfer, and remote process
  capability as infrastructure. They may not own Run/Authority/Completion.
- [ ] Ensure local and remote shells produce the same AIP receipts and
  Presentation semantics.
- [ ] Delete retired ACP/Remote Controller hot paths and run the dependency gate.

### Task 9: Migrate Serve And Automation Callers

- [ ] Replace the legacy HTTP/SSE Controller server with AIP actions/events, or
  remove it from production if no longer a supported product entry.
- [ ] Migrate bot, heartbeat, recovery, and other top-level submitters to typed
  AIP actions without creating hidden Runs or restoring old authority.
- [ ] Prove every remaining top-level input enters AIP exactly once.
- [ ] Independently review and commit P4.

## P5: Release Closure

### Task 10: Full Verification And Windows Candidate

- [ ] Run AIP, all Go packages per package, `go vet`, Desktop Go, frontend,
  Node, PowerShell, encoding, `git diff --check`, and install-layout checks.
- [ ] Run black-box Desktop/CLI/ACP/Remote scenarios, including Word/PDF inputs,
  two parallel Runs, same-workspace apply serialization, crash/restart, and
  Worker false-success/authority-escalation attempts.
- [ ] Run the real-model evaluation matrix without treating model/environment
  failures as AIP fixes. Preserve receipts and redact credentials.
- [ ] Build a reproducible candidate with revision and artifact hashes.
- [ ] Verify Desktop shortcut and a fresh terminal `aip` resolve to that same
  candidate. Preserve the previous installed build and user data until all
  checks pass.
- [ ] Update version/about/open-source notices and stage reports honestly.
- [ ] Independently review the final branch, resolve findings with tests, and
  commit the release candidate.
- [ ] Publish only after the local candidate, source revision, and remote branch
  are identical. Do not claim completion from test counts alone.

## Completion Gate

Completion requires all anti-shell E2E behavior to pass and a final ownership
audit showing no production path where the legacy product can independently
grant Authority, terminate a Run, declare completion, decide Delivery, or
define user-facing task meaning. Environment-only test blocks and real-model
limitations must be reported separately; they cannot be hidden by AIP code.
