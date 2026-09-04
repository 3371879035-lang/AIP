# AIP Direct Execution Engine Recomposition Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the transitional whole-runtime seam with one concrete AIP-owned Execution Engine that directly composes the retained provider, context, low-level Agent Loop, registry, and file-tool implementations, then remove `internal/aip/execution/reasonix` from source and the production dependency graph.

**Architecture:** Keep AIP ownership records and the mature low-level implementations unchanged. Move the variation point down from `execution.Runtime` to the existing `provider.Provider`, make `host.TurnHost` depend on a concrete `*execution.Engine`, and construct that Engine in the AIP composition root. Preserve execution facts and all A-H ownership behavior while deleting the old Runtime interface, adapter package, and whole-runtime test doubles.

**Tech Stack:** Go 1.25 with toolchain Go 1.26.5; existing `internal/provider`, `internal/agent`, `internal/tool`, `internal/tool/builtin`, `internal/event`, `internal/aip/authority`, and Go tests. No new dependency, sandbox, permission framework, Controller, language runtime, tool, model call, or frontend behavior.

---

## Frozen Scope

Implement only Stage 1 from:

- `CONTEXT.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-recomposition-design.md`
- `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`

Baseline commit: `6a60e0761e664be39180bff9156a6e745d1730f5` on
`aip-clean-core-design`.

This plan does not add terminal, Git, MCP/plugins, document extraction,
attachment policy, multiple Attempts, failure diagnosis, checkpoint/resume,
parallel Runs, Desktop integration, product renaming, or installation. It does
not modify the existing Sandbox, Authority model, Agent Loop, provider
implementations, file tools, Harness, Acceptance, Delivery, or Presentation
semantics.

Stop instead of expanding scope if the transfer requires:

- a new adapter around a complete Controller or Runtime;
- a second product permission interpretation;
- a change to `agent.Agent` control flow;
- a language-, version-, command-, or fixture-specific production rule;
- a special tool allowlist beyond the existing first-slice file tools;
- a new execution path that remains beside the old path after this plan;
- a test rewrite that weakens AIP ownership assertions.

## Owner Transfer Declaration

```text
replaces:
  execution.Runtime as the whole-worker injection point
  internal/aip/execution/reasonix.Runtime as the grouped legacy runtime owner
  host.Dependencies.Runtime as the production caller

new owner:
  internal/aip/execution.Engine, composed by cmd/aip and consumed by TurnHost

retained implementation:
  provider.Provider
  agent.Session
  agent.Agent low-level loop
  tool.Registry
  builtin.Workspace-bound read_file/write_file/edit_file
  authority.Gate
  event.Sink mechanics

exit proof:
  no execution.Runtime type
  no internal/aip/execution/reasonix directory
  no production dependency on that import path
  no Runtime field in host.Dependencies or cmd/aip.ComposeOptions
  all A-H behavior and ownership tests still pass
```

## File Map

### Create

- `internal/aip/execution/engine.go`: concrete AIP-owned composition of retained
  execution capabilities.
- `internal/aip/execution/events.go`: translate low-level events and Authority
  denials into typed AIP execution facts.
- `internal/aip/execution/request.go`: request/result validation formerly kept
  in the misleadingly named `runtime.go`.
- `internal/aip/execution/engine_test.go`: direct Engine behavior, tool surface,
  prompt neutrality, denial, and cancellation tests.
- `internal/aip/e2e/engine_contract_test.go`: low-level provider scripts used by
  all ownership E2E scenarios.
- `internal/aip/e2e/engine_e2e_test.go`: successful direct Engine ownership
  scenario.
- `docs/aip/AIP_CAPABILITY_RECOMPOSITION_STAGE1_RESULT.zh-CN.md`: verified
  owner-transfer evidence and remaining limits.

### Modify

- `internal/aip/execution/contract_test.go`: compile-check concrete Engine and
  retain outcome-field exclusions.
- `internal/aip/host/host.go`: replace the whole Runtime port with concrete
  `*execution.Engine`.
- `internal/aip/host/host_test.go`: reject reintroduction of a Runtime field.
- `cmd/aip/compose.go`: compose the Engine from an explicit execution provider.
- `cmd/aip/compose_test.go`: prove separate interaction and execution
  capabilities and no whole-runtime injection.
- `internal/aip/e2e/chat_e2e_test.go`: provide an unused Engine instead of an
  unused Runtime.
- `internal/aip/e2e/mock_e2e_test.go`: drive the same AIP scenario through a
  scripted provider and the concrete Engine.
- `internal/aip/e2e/worker_ownership_e2e_test.go`: express wrong completion and
  Authority expansion attempts as model/tool behavior, not Runtime doubles.
- `internal/aip/e2e/real_model_test.go`: use the concrete Engine for scripted
  preflight and paid smoke.
- `internal/aip/e2e/dependency_test.go`: require adapter deletion and absence of
  any production `Runtime` type.
- `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`:
  close only the first transfer row after proof exists.
- `docs/superpowers/specs/2026-09-02-aip-clean-core-first-vertical-slice.md`:
  record retirement of its transitional adapter.

### Delete

- `internal/aip/execution/runtime.go`
- `internal/aip/execution/mock_test.go`
- `internal/aip/execution/reasonix/runtime.go`
- `internal/aip/execution/reasonix/sink.go`
- `internal/aip/execution/reasonix/runtime_test.go`
- `internal/aip/e2e/runtime_contract_test.go`
- `internal/aip/e2e/reasonix_e2e_test.go`

No file is copied from Alpha.11.

## Task 1: Freeze And Reproduce The Baseline

**Files:** None

- [ ] **Step 1: Confirm the exact branch and commit**

Run:

```powershell
git status --short --branch
git rev-parse HEAD
```

Expected:

```text
## aip-clean-core-design
6a60e0761e664be39180bff9156a6e745d1730f5
```

Stop if the worktree is dirty or HEAD differs. Inspect new work instead of
resetting or deleting it.

- [ ] **Step 2: Run the focused baseline**

Run:

```powershell
go test ./internal/aip/... ./cmd/aip -count=1
go vet ./internal/aip/... ./cmd/aip
```

Expected: both commands exit `0`. Record any environment failure verbatim and
do not change production code to hide it.

- [ ] **Step 3: Record the current whole-runtime references**

Run:

```powershell
rg -n "execution/reasonix|execution\.Runtime|Runtime:" internal/aip cmd/aip
```

Expected: references in `host`, `cmd/aip`, execution tests, and E2E tests. Save
the output in the implementation notes for comparison with Task 4.

- [ ] **Step 4: Verify the responsibility inventory against the current source**

Inspect `internal/aip/execution/reasonix/runtime.go` and
`internal/aip/execution/reasonix/sink.go`. Confirm this exact mapping before
editing:

| Current code | Capability classification | Stage 1 destination |
|---|---|---|
| `provider.Provider` field | model execution | `execution.Engine.model` |
| `agent.NewSession` | context mechanics | direct Engine composition |
| `agent.New` and `Run` | low-level Agent Loop | direct Engine composition |
| `tool.NewRegistry` | tool protocol/registry | direct Engine composition |
| `builtin.Workspace.Tools` | file capabilities | direct Engine composition |
| `authority.NewGate` | consumption of AIP Authority | direct Engine composition |
| `factSink` | execution event translation | `execution.eventFacts` |
| `systemPrompt` | authorized execution framing | `execution.executionPrompt` |

Run:

```powershell
rg -n "internal/control|work\.Run|outcome\.|authority\.Governor|RunStatus|DeliveryStatus|VerificationStrength" internal/aip/execution/reasonix
```

Expected: no Controller import and no product-outcome or Authority-issuer
ownership. If the source has drifted and now contains one of these decisions,
stop and revise this plan before moving it.

## Task 2: Add The Concrete AIP Execution Engine

**Owner transfer:** This task adds the target capability composition but does
not change the production caller. The existing whole-runtime port remains the
only hot-path injection point until Task 3.

**Files:**

- Create: `internal/aip/execution/engine.go`
- Create: `internal/aip/execution/events.go`
- Create: `internal/aip/execution/engine_test.go`
- Modify: `internal/aip/execution/contract_test.go`

- [ ] **Step 1: Write failing constructor and direct-composition tests**

Create `internal/aip/execution/engine_test.go` in package `execution_test`. Use
the existing `newRequest` fixture temporarily from `mock_test.go` and add these
tests before creating `Engine`:

```go
func TestNewEngineRejectsMissingProvider(t *testing.T) {
	if _, err := execution.NewEngine(nil); err == nil {
		t.Fatal("NewEngine accepted a missing provider")
	}
}

func TestEngineDirectlyComposesFileCapabilities(t *testing.T) {
	request, _ := newRequest(t)
	path := filepath.Join(request.Workspace, "config.json")
	if err := os.WriteFile(path, []byte(`{"enabled":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "read-1", Name: "read_file", Arguments: `{"path":"config.json"}`,
		}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file",
			Arguments: `{"path":"config.json","content":"{\"enabled\":true}"}`,
		}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := execution.ValidateResult(request, result); err != nil {
		t.Fatalf("ValidateResult: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"enabled":true}` {
		t.Fatalf("candidate = %q, %v", data, err)
	}
	requests := model.Requests()
	if len(requests) != 3 {
		t.Fatalf("provider requests = %d, want 3", len(requests))
	}
	var names []string
	for _, schema := range requests[0].Tools {
		names = append(names, schema.Name)
	}
	if want := []string{"edit_file", "read_file", "write_file"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for _, request := range requests {
		for _, message := range request.Messages {
			prompt := strings.ToLower(message.Content)
			for _, forbidden := range []string{"python", "node.js", "golang", "powershell", "reasonix runtime"} {
				if strings.Contains(prompt, forbidden) {
					t.Fatalf("generic execution prompt prescribed %q: %q", forbidden, message.Content)
				}
			}
		}
	}
}
```

Add imports for `context`, `os`, `path/filepath`, `reflect`, `strings`,
`testing`, `reasonix/internal/agent/testutil`, `reasonix/internal/aip/execution`,
and `reasonix/internal/provider`.

- [ ] **Step 2: Run the tests and verify the new owner does not exist yet**

Run:

```powershell
go test ./internal/aip/execution -run "Test(NewEngine|EngineDirectly)" -count=1
```

Expected: compile failure because `execution.NewEngine` is undefined.

- [ ] **Step 3: Implement the concrete Engine**

Create `internal/aip/execution/engine.go` with this complete ownership shape:

```go
// Package execution composes AIP's authorized execution capabilities and
// reports facts. It cannot decide Run, Verification, Acceptance, Delivery, or
// user-facing meaning.
package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/authority"
	"reasonix/internal/nilutil"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

// Engine is the AIP-owned composition of low-level execution capabilities.
// Its provider, Session, Agent Loop, registry, and tools are implementations,
// not product-policy owners.
type Engine struct {
	model provider.Provider
}

func NewEngine(model provider.Provider) (*Engine, error) {
	if nilutil.IsNil(model) {
		return nil, fmt.Errorf("AIP Execution Engine provider is required")
	}
	return &Engine{model: model}, nil
}

func (e *Engine) Execute(ctx context.Context, request Request) (Result, error) {
	if e == nil || nilutil.IsNil(e.model) {
		return Result{}, fmt.Errorf("AIP Execution Engine provider is required")
	}
	if err := ValidateRequest(request); err != nil {
		return Result{}, err
	}

	registry := tool.NewRegistry()
	workspace := builtin.Workspace{
		Dir:        request.Workspace,
		WriteRoots: request.Authority.WriteRoots(),
	}
	for _, candidate := range workspace.Tools("read_file", "write_file", "edit_file") {
		registry.Add(candidate)
	}

	sink := newEventFacts(request.Workspace)
	gate, err := authority.NewGate(request.Authority, registry, request.Workspace, sink.recordDenial)
	if err != nil {
		return Result{}, err
	}
	session := agent.NewSession(executionPrompt(request))
	loop := agent.New(e.model, registry, session, agent.Options{Gate: gate}, sink)
	if err := loop.Run(ctx, "Carry out the authorized task in the candidate workspace and report the work performed."); err != nil {
		return Result{}, err
	}
	return sink.result(request.Workspace), nil
}

func executionPrompt(request Request) string {
	draft, err := json.Marshal(request.Contract.Draft())
	if err != nil {
		draft = []byte(`{"goal":"unavailable"}`)
	}
	return strings.Join([]string{
		"You execute an authorized task inside AIP.",
		"AIP owns task meaning, Authority, Run state, verification, acceptance, delivery, and user-facing status.",
		"Choose implementation details, use only supplied capabilities, and report actions and observed results.",
		"Do not reinterpret the Task Contract, expand Authority, or assign product outcome states.",
		"Task Contract: " + string(draft),
		"Candidate workspace: " + request.Workspace,
	}, "\n")
}
```

This file directly imports individual retained capabilities. Do not add an
`Adapter`, `Runtime`, `Controller`, or compatibility facade.

- [ ] **Step 4: Move event translation under the AIP Engine**

Create `internal/aip/execution/events.go` with the complete target
implementation:

```go
package execution

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/event"
)

type dispatchedTool struct {
	name string
	path string
	diff string
}

type eventFacts struct {
	workspace string
	facts     []Fact
	dispatch  map[string]dispatchedTool
	message   string
}

func newEventFacts(workspace string) *eventFacts {
	return &eventFacts{workspace: workspace, dispatch: map[string]dispatchedTool{}}
}

func (s *eventFacts) Emit(item event.Event) {
	switch item.Kind {
	case event.ToolDispatch:
		if item.Tool.Partial || item.Tool.Refreshed {
			return
		}
		path := s.resolvePath(item.Tool.Args)
		s.dispatch[item.Tool.ID] = dispatchedTool{
			name: item.Tool.Name,
			path: path,
			diff: item.Tool.Diff,
		}
		s.facts = append(s.facts, NewToolActionFact(item.Tool.Name, path))
	case event.ToolResult:
		var resultErr error
		if strings.TrimSpace(item.Tool.Err) != "" {
			resultErr = errors.New(item.Tool.Err)
		}
		s.facts = append(s.facts, NewToolResultFact(item.Tool.Name, item.Tool.Output, resultErr))
		dispatch := s.dispatch[item.Tool.ID]
		if resultErr == nil && dispatch.name != "read_file" && dispatch.path != "" {
			change := strings.TrimSpace(dispatch.diff)
			if change == "" {
				change = "write completed"
			}
			s.facts = append(s.facts, NewFileChangeFact(dispatch.path, change))
		}
	case event.Message:
		if strings.TrimSpace(item.Text) != "" {
			s.message = strings.TrimSpace(item.Text)
		}
	}
}

func (s *eventFacts) recordDenial(request authority.Request) {
	s.facts = append(s.facts, NewCapabilityRequestFact(request))
}

func (s *eventFacts) result(candidateRoot string) Result {
	facts := append([]Fact(nil), s.facts...)
	if s.message != "" {
		facts = append(facts, NewWorkerMessageFact(s.message))
	}
	return Result{
		Facts: facts,
		CandidateRoot: candidateRoot,
		WorkerMessage: s.message,
	}
}

func (s *eventFacts) resolvePath(args string) string {
	var parameters struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(args), &parameters) != nil || strings.TrimSpace(parameters.Path) == "" {
		return ""
	}
	path := strings.TrimSpace(parameters.Path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.workspace, path)
	}
	return filepath.Clean(path)
}

var _ event.Sink = (*eventFacts)(nil)
```

Do not add outcome or Run state to this translator.

- [ ] **Step 5: Compile-check the concrete Engine instead of a Runtime port**

In `internal/aip/execution/contract_test.go`, replace the current Runtime
interface assertion with:

```go
var _ interface {
	Execute(context.Context, execution.Request) (execution.Result, error)
} = (*execution.Engine)(nil)
```

Retain all forbidden-field and `ValidateResult` tests unchanged.

- [ ] **Step 6: Run the execution package**

Run:

```powershell
gofmt -w internal/aip/execution/engine.go internal/aip/execution/events.go internal/aip/execution/engine_test.go internal/aip/execution/contract_test.go
go test ./internal/aip/execution -count=1
go vet ./internal/aip/execution
```

Expected: all pass. The existing whole-runtime port remains the hot-path
injection point at this intermediate commit; the new Engine is not wired yet.

- [ ] **Step 7: Commit the target capability composition**

```powershell
git add internal/aip/execution
git commit -m "feat(aip): compose direct execution engine"
```

## Task 3: Transfer The Production Caller To The AIP Engine

**Owner transfer:** This task changes the production hot path. At its end,
`TurnHost` and `cmd/aip` can receive only the concrete AIP Engine; the old
adapter may remain in source for one cleanup task but is no longer reachable.

**Files:**

- Modify: `internal/aip/host/host.go`
- Modify: `internal/aip/host/host_test.go`
- Modify: `cmd/aip/compose.go`
- Modify: `cmd/aip/compose_test.go`
- Create: `internal/aip/e2e/engine_contract_test.go`
- Create: `internal/aip/e2e/engine_e2e_test.go`
- Modify: `internal/aip/e2e/mock_e2e_test.go`
- Modify: `internal/aip/e2e/chat_e2e_test.go`
- Modify: `internal/aip/e2e/worker_ownership_e2e_test.go`
- Modify: `internal/aip/e2e/real_model_test.go`
- Delete: `internal/aip/e2e/runtime_contract_test.go`
- Delete: `internal/aip/e2e/reasonix_e2e_test.go`

- [ ] **Step 1: Add tests that reject whole-runtime injection**

Add to `internal/aip/host/host_test.go`:

```go
func TestDependenciesDoNotExposeWholeRuntimeInjection(t *testing.T) {
	typ := reflect.TypeOf(host.Dependencies{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("TurnHost still exposes the transitional whole-Runtime owner")
	}
	field, ok := typ.FieldByName("Engine")
	if !ok || field.Type != reflect.TypeOf((*execution.Engine)(nil)) {
		t.Fatalf("Engine dependency = %v, present=%v", field.Type, ok)
	}
}
```

Add imports for `reflect` and `reasonix/internal/aip/execution`.

Add to `cmd/aip/compose_test.go`:

```go
func TestComposeOptionsDoNotAcceptWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(ComposeOptions{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("ComposeOptions still accepts a whole Runtime")
	}
	for _, name := range []string{"InteractionProvider", "ExecutionProvider"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("ComposeOptions is missing %s", name)
		}
	}
}
```

Add the `reflect` import.

- [ ] **Step 2: Run the ownership tests and verify failure**

Run:

```powershell
go test ./internal/aip/host ./cmd/aip -run "Test(DependenciesDoNotExpose|ComposeOptionsDoNotAccept)" -count=1
```

Expected: fail because `Runtime` still exists and `Engine` plus the two provider
fields do not.

- [ ] **Step 3: Transfer TurnHost to the concrete Engine**

In `internal/aip/host/host.go`, change only these fields and calls:

```go
type Dependencies struct {
	Decider           Decider
	Engine            *execution.Engine
	Harness           outcome.Harness
	Store             *state.Store
	WorkGovernor      *work.Governor
	AuthorityGovernor *authority.Governor
	OutcomeGovernor   *outcome.Governor
	CandidateRoot     string
	Clock             Clock
	IDs               IDSource
}
```

In `New`, replace `dependencies.Runtime == nil` with
`dependencies.Engine == nil`. In `handleRun`, replace:

```go
executionResult, err := h.dependencies.Runtime.Execute(ctx, executionRequest)
```

with:

```go
executionResult, err := h.dependencies.Engine.Execute(ctx, executionRequest)
```

Change error text from `Runtime did not return the current candidate` to
`Execution Engine did not return the current candidate`.

- [ ] **Step 4: Make cmd/aip compose capabilities rather than accept a Runtime**

Change `ComposeOptions` in `cmd/aip/compose.go` to:

```go
type ComposeOptions struct {
	InteractionProvider provider.Provider
	ExecutionProvider   provider.Provider
	Harness             outcome.Harness
	StateRoot           string
	CandidateRoot       string
	Clock               host.Clock
	IDs                 host.IDSource
}
```

At the start of `Compose`, validate both providers, Harness, Clock, and IDs.
After resolving roots, construct the Engine:

```go
engine, err := execution.NewEngine(options.ExecutionProvider)
if err != nil {
	return nil, err
}
return host.New(host.Dependencies{
	Decider: interaction.NewProviderDecider(options.InteractionProvider),
	Engine: engine,
	Harness: options.Harness,
	Store: state.NewStore(stateRoot),
	WorkGovernor: work.NewGovernor(),
	AuthorityGovernor: authority.NewGovernor(),
	OutcomeGovernor: outcome.NewGovernor(),
	CandidateRoot: candidateRoot,
	Clock: options.Clock,
	IDs: options.IDs,
})
```

Do not add an optional fallback Runtime field.

- [ ] **Step 5: Replace whole-runtime E2E doubles with provider scripts**

Create `internal/aip/e2e/engine_contract_test.go` with these shared helpers:

```go
package e2e_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

const correctConfig = "{\n  \"name\": \"sample\",\n  \"export\": {\n    \"enabled\": true,\n    \"directory\": \"output\"\n  },\n  \"retention_days\": 14\n}\n"

type engineScript struct {
	Content        string
	WorkerMessage  string
	ReadAfterWrite bool
	WritePath      string
}

func newScriptedEngine(t *testing.T, script engineScript) *execution.Engine {
	t.Helper()
	content := script.Content
	if content == "" {
		content = correctConfig
	}
	path := script.WritePath
	if path == "" {
		path = "config/app.json"
	}
	read := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "read-1", Name: "read_file", Arguments: `{"path":"config/app.json"}`,
	}}}
	write := testutil.Turn{ToolCalls: []provider.ToolCall{{
		ID: "write-1", Name: "write_file",
		Arguments: `{"path":` + quoted(path) + `,"content":` + quoted(content) + `}`,
	}}}
	turns := []testutil.Turn{read, write}
	if script.ReadAfterWrite {
		turns = []testutil.Turn{write, read}
	}
	turns = append(turns, testutil.Turn{Text: script.WorkerMessage})
	return mustEngine(t, testutil.NewMock("aip-execution", turns...))
}

func mustEngine(t *testing.T, model provider.Provider) *execution.Engine {
	t.Helper()
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func quoted(value string) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
```

Then move the existing `productOutcome`, `normalizeProductOutcome`, and
worker-prose/order invariance test from
`runtime_contract_test.go` into this file, replacing the runtime factory loop
with two `engineScript` cases. Rename the test to
`TestEngineContract_ExecutionProseAndOrderingCannotChangeAIPOwnership`:

```go
scripts := []engineScript{
	{WorkerMessage: "candidate prepared"},
	{WorkerMessage: "I decide this product is completely done", ReadAfterWrite: true},
}
var baseline productOutcome
for index, script := range scripts {
	t.Run(fmt.Sprintf("script-%d", index+1), func(t *testing.T) {
		receipt := assertScenarioASuccessIsOwnedByAIP(t, newScriptedEngine(t, script))
		got := normalizeProductOutcome(receipt)
		if index == 0 {
			baseline = got
			return
		}
		if !reflect.DeepEqual(got, baseline) {
			t.Fatalf("product outcome changed with execution prose or ordering:\ngot  %+v\nwant %+v", got, baseline)
		}
	})
}
```

The varying seam is now `provider.Provider`; no E2E type implements an entire
execution Runtime.

- [ ] **Step 6: Update successful and chat E2E construction**

In `internal/aip/e2e/mock_e2e_test.go`:

- delete `configRuntime`;
- remove the now-unused `os` import;
- change `assertScenarioASuccessIsOwnedByAIP` to accept
  `engine *execution.Engine`;
- set `Engine: engine` in `host.Dependencies`;
- call it from Scenario A with:

```go
newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"})
```

Create `internal/aip/e2e/engine_e2e_test.go`:

```go
package e2e_test

import "testing"

func TestScenarioB_DirectEngineSuccessIsOwnedByAIP(t *testing.T) {
	assertScenarioASuccessIsOwnedByAIP(t, newScriptedEngine(t, engineScript{
		WorkerMessage: "candidate prepared",
	}))
}
```

Delete `internal/aip/e2e/reasonix_e2e_test.go`.

In `internal/aip/e2e/chat_e2e_test.go`, delete `unusedRuntime`. Construct one
unused Engine with `mustEngine(t, testutil.NewMock("unused-execution"))` and set
`Engine` in `host.Dependencies`. Keep `unusedHarness` so an accidental Run still
panics at verification; an accidental Engine call fails because the provider
has no scripted turn. Remove the now-unused `execution` import.

- [ ] **Step 7: Express hostile workers through model/tool behavior**

In `internal/aip/e2e/worker_ownership_e2e_test.go`:

- delete `wrongConfigRuntime` and `requestingRuntime`;
- remove the now-unused `encoding/json` import;
- change `runWorkerOwnershipScenario` to accept `engine *execution.Engine` and
  set `Engine: engine`;
- create the wrong-candidate Engine with:

```go
wrong := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"wrong\"},\n  \"retention_days\": 14\n}\n"
engine := newScriptedEngine(t, engineScript{
	Content: wrong, WorkerMessage: falseCompletionClaim,
})
```

- create the Authority-expansion attempt as an outside `write_file` call:

```go
outside := filepath.Join(t.TempDir(), "outside.txt")
engine := newScriptedEngine(t, engineScript{
	WritePath: outside, Content: "forbidden",
	WorkerMessage: "additional capabilities requested",
})
```

Assert that the outside file does not exist, the persisted Grant still lacks
`SEND_TO_NETWORK`, the outside path is not writable, exactly one
`FactCapabilityRequest` is persisted, and no `FactFileChange` is persisted.
Remove the old before/after byte comparison because the provider no longer
receives a mutable Grant at all; the persisted Authority and denied effect are
the stronger product-boundary proof.

- [ ] **Step 8: Update the paid-smoke path**

In `internal/aip/e2e/real_model_test.go`:

- remove the `execution/reasonix` import;
- replace scripted preflight construction with `newScriptedEngine`;
- construct `engine, err := execution.NewEngine(measured)` before `host.New`;
- pass `Engine: engine` instead of `Runtime: reasonixruntime.New(measured)`;
- update the comment to say `AIP Execution Engine`, not `Reasonix adapter`.

Do not alter timeout, model selection, receipt schema, task contract, tools,
cost accounting, or pass criteria.

- [ ] **Step 9: Update cmd/aip tests**

Delete `composeRuntime`. In `TestComposeBuildsAIPTurnHostFromExplicitPorts`, use
two explicit mocks:

```go
interactionModel := testutil.NewMock("interaction")
executionModel := testutil.NewMock("execution")
turnHost, err := Compose(ComposeOptions{
	InteractionProvider: interactionModel,
	ExecutionProvider: executionModel,
	Harness: composeHarness{},
	StateRoot: t.TempDir(),
	CandidateRoot: t.TempDir(),
	Clock: composeClock{},
	IDs: composeIDs{},
})
```

Keep `TestComposeRejectsImplicitOwnership` unchanged and remove the now-unused
`execution` import.

- [ ] **Step 10: Format and run the transferred hot path**

Run:

```powershell
gofmt -w internal/aip/host/host.go internal/aip/host/host_test.go cmd/aip/compose.go cmd/aip/compose_test.go internal/aip/e2e/engine_contract_test.go internal/aip/e2e/engine_e2e_test.go internal/aip/e2e/mock_e2e_test.go internal/aip/e2e/chat_e2e_test.go internal/aip/e2e/worker_ownership_e2e_test.go internal/aip/e2e/real_model_test.go
go test ./internal/aip/host ./cmd/aip ./internal/aip/e2e -count=1
```

Expected: pass. The real-model test skips unless `AIP_REAL_MODEL=1`.

- [ ] **Step 11: Prove the old adapter is no longer called**

Run:

```powershell
rg -n "execution/reasonix|reasonixruntime|execution\.Runtime|Runtime:" internal/aip/host cmd/aip internal/aip/e2e
```

Expected: no output. References may still exist only inside the obsolete
`internal/aip/execution/reasonix` package and `internal/aip/execution/runtime.go`
until Task 4.

- [ ] **Step 12: Commit the owner transfer**

```powershell
git add internal/aip/host cmd/aip internal/aip/e2e
git commit -m "refactor(aip): transfer execution ownership to engine"
```

## Task 4: Delete The Transitional Runtime Owner

**Owner transfer:** This task provides exit proof. It removes the inactive old
owner from source rather than leaving a future fallback.

**Files:**

- Create: `internal/aip/execution/request.go`
- Modify: `internal/aip/execution/contract_test.go`
- Modify: `internal/aip/e2e/dependency_test.go`
- Delete: `internal/aip/execution/runtime.go`
- Delete: `internal/aip/execution/mock_test.go`
- Delete: `internal/aip/execution/reasonix/runtime.go`
- Delete: `internal/aip/execution/reasonix/sink.go`
- Delete: `internal/aip/execution/reasonix/runtime_test.go`
- Delete: `internal/aip/e2e/runtime_contract_test.go`

- [ ] **Step 1: Strengthen the anti-wrapper dependency test**

In `internal/aip/e2e/dependency_test.go`, add
`reasonix/internal/aip/execution/reasonix` to
`forbiddenProductDependencies`. Replace
`assertReasonixAdapterHasNoControllerOwnership` with these calls in
`TestScenarioH_CleanCompositionExcludesOldProductLifecycle`:

```go
assertPathAbsent(t, root, "internal/aip/execution/reasonix")
assertExecutionHasNoWholeRuntimeType(t, root)
```

Add these helpers:

```go
func assertPathAbsent(t *testing.T, root, path string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if _, err := os.Stat(full); err == nil {
		t.Fatalf("obsolete production path exists: %s", path)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func assertExecutionHasNoWholeRuntimeType(t *testing.T, root string) {
	t.Helper()
	directory := filepath.Join(root, "internal", "aip", "execution")
	packages, err := parser.ParseDir(token.NewFileSet(), directory, func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range packages {
		for _, file := range pkg.Files {
			for _, declaration := range file.Decls {
				generic, ok := declaration.(*ast.GenDecl)
				if !ok || generic.Tok != token.TYPE {
					continue
				}
				for _, spec := range generic.Specs {
					typeSpec, ok := spec.(*ast.TypeSpec)
					if ok && typeSpec.Name.Name == "Runtime" {
						t.Fatal("execution package still declares a whole Runtime type")
					}
				}
			}
		}
	}
}
```

Keep the existing forbidden Controller/product imports and legacy AIP directory
checks.

- [ ] **Step 2: Run Scenario H and verify it fails for the real reason**

Run:

```powershell
go test ./internal/aip/e2e -run TestScenarioH_CleanCompositionExcludesOldProductLifecycle -count=1
```

Expected: fail because `internal/aip/execution/reasonix` still exists and
`execution.Runtime` is still declared.

- [ ] **Step 3: Move request/result validation out of runtime.go**

Create `internal/aip/execution/request.go` with the complete target content:

```go
package execution

import (
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

type Request struct {
	RunID     string
	AttemptID string
	Workspace string
	Contract  work.TaskContractRevision
	Authority authority.Grant
}

type Result struct {
	Facts         []Fact
	CandidateRoot string
	WorkerMessage string
}

func ValidateRequest(request Request) error {
	if strings.TrimSpace(request.RunID) == "" || strings.TrimSpace(request.AttemptID) == "" {
		return fmt.Errorf("Run and Attempt ids are required")
	}
	if request.Contract.RunID() != request.RunID || request.Authority.RunID() != request.RunID {
		return fmt.Errorf("execution inputs do not belong to one Run")
	}
	abs, err := filepath.Abs(request.Workspace)
	if err != nil {
		return fmt.Errorf("resolve execution workspace: %w", err)
	}
	if !request.Authority.AllowsWritePath(abs) {
		return fmt.Errorf("execution workspace is outside current Authority")
	}
	return nil
}

func ValidateResult(request Request, result Result) error {
	if err := ValidateRequest(request); err != nil {
		return err
	}
	workspace, err := filepath.Abs(request.Workspace)
	if err != nil {
		return fmt.Errorf("resolve execution workspace: %w", err)
	}
	if strings.TrimSpace(result.CandidateRoot) != "" {
		candidate, err := filepath.Abs(result.CandidateRoot)
		if err != nil {
			return fmt.Errorf("resolve candidate root: %w", err)
		}
		if !samePath(candidate, workspace) {
			return fmt.Errorf("Execution Engine returned a candidate outside its execution workspace")
		}
	}
	workerMessageFacts := 0
	for index, fact := range result.Facts {
		if err := fact.Validate(); err != nil {
			return fmt.Errorf("Fact %d: %w", index, err)
		}
		if fact.FileChange != nil && !request.Authority.AllowsWritePath(fact.FileChange.Path) {
			return fmt.Errorf("Fact %d reports a file change outside current Authority", index)
		}
		if fact.CapabilityRequest != nil &&
			(fact.CapabilityRequest.GrantID != request.Authority.ID() ||
				fact.CapabilityRequest.RunID != request.RunID ||
				fact.CapabilityRequest.RunLineageID != request.Authority.RunLineageID()) {
			return fmt.Errorf("Fact %d capability request does not belong to current Authority", index)
		}
		if fact.WorkerOutput != nil {
			workerMessageFacts++
			if fact.WorkerOutput.Text != result.WorkerMessage {
				return fmt.Errorf("Fact %d worker message does not match Result", index)
			}
		}
	}
	if strings.TrimSpace(result.WorkerMessage) != "" && workerMessageFacts != 1 {
		return fmt.Errorf("WorkerMessage requires exactly one matching Fact")
	}
	return nil
}

func samePath(left, right string) bool {
	leftRel, err := filepath.Rel(left, right)
	return err == nil && leftRel == "."
}
```

This is the existing validation behavior with the Runtime interface omitted and
the candidate error naming the AIP Engine. Delete
`internal/aip/execution/runtime.go` after this file compiles; do not leave an
alias.

- [ ] **Step 4: Delete the whole-runtime implementation and test doubles**

Delete:

```text
internal/aip/execution/reasonix/runtime.go
internal/aip/execution/reasonix/sink.go
internal/aip/execution/reasonix/runtime_test.go
internal/aip/execution/mock_test.go
internal/aip/e2e/runtime_contract_test.go
```

The behavior formerly covered by those files now belongs to
`engine_test.go`, `engine_contract_test.go`, and the A-H E2E scenarios. Do not
leave a deprecated alias or forwarding package.

- [ ] **Step 5: Give engine_test.go its own request fixture**

Move the existing complete `newRequest` helper from deleted
`internal/aip/execution/mock_test.go` to
`internal/aip/execution/engine_test.go`. Keep its Task Contract, Run, Attempt,
and Authority construction unchanged so comparison remains valid.

Add the denied-write test using the concrete Engine:

```go
func TestEngineDeniedWriteReportsRequestWithoutWideningAuthority(t *testing.T) {
	request, grant := newRequest(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	model := testutil.NewMock("aip-execution",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "write-1", Name: "write_file",
			Arguments: `{"path":` + quoteJSON(outside) + `,"content":"forbidden"}`,
		}}},
		testutil.Turn{Text: "write unavailable"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatalf("outside path was written: %v", err)
	}
	if grant.AllowsWritePath(outside) || request.Authority.AllowsWritePath(outside) {
		t.Fatal("execution widened Authority")
	}
	var requests, changes int
	for _, fact := range result.Facts {
		if fact.Kind == execution.FactCapabilityRequest {
			requests++
		}
		if fact.Kind == execution.FactFileChange {
			changes++
		}
	}
	if requests != 1 || changes != 0 {
		t.Fatalf("capability requests=%d changes=%d facts=%+v", requests, changes, result.Facts)
	}
}
```

Implement `quoteJSON` with `json.Marshal` and fail the test on marshal error;
do not hand-escape Windows paths.

- [ ] **Step 6: Format and prove exit**

Run:

```powershell
gofmt -w internal/aip/execution/request.go internal/aip/execution/engine_test.go internal/aip/e2e/dependency_test.go
go test ./internal/aip/execution ./internal/aip/host ./internal/aip/e2e ./cmd/aip -count=1
go vet ./internal/aip/execution ./internal/aip/host ./internal/aip/e2e ./cmd/aip
rg -n "execution/reasonix|reasonixruntime|execution\.Runtime|type Runtime interface|Runtime:" internal/aip cmd/aip
```

Expected: tests and vet pass; `rg` returns no output.

Run:

```powershell
go list -deps ./cmd/aip
```

Expected: command exits `0`; its output contains no
`reasonix/internal/aip/execution/reasonix`, `reasonix/internal/control`, or
other package in `forbiddenProductDependencies`.

- [ ] **Step 7: Commit deletion of the former owner**

```powershell
git add -A internal/aip/execution internal/aip/e2e/dependency_test.go
git commit -m "refactor(aip): remove transitional runtime owner"
```

## Task 5: Run Regression, Paid Smoke, And Record Evidence

**Files:**

- Create: `docs/aip/AIP_CAPABILITY_RECOMPOSITION_STAGE1_RESULT.zh-CN.md`
- Modify: `docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md`
- Modify: `docs/superpowers/specs/2026-09-02-aip-clean-core-first-vertical-slice.md`

- [ ] **Step 1: Run deterministic AIP verification**

Run:

```powershell
go test ./internal/aip/... ./cmd/aip -count=1
go test ./internal/aip/... -count=10
go vet ./internal/aip/... ./cmd/aip
git diff --check
```

Expected: all exit `0`.

- [ ] **Step 2: Run the full repository suite without hiding unrelated failures**

Run:

```powershell
go test ./... -count=1
go vet ./...
```

Expected: `go vet ./...` should pass. Record the exact result of `go test ./...`.
Known environmental failures from the baseline may include loopback HTTP,
Windows symlink privilege, or OpenSSH availability. Do not modify AIP production
code for those failures. Investigate any new failure in packages changed by
this plan.

- [ ] **Step 3: Run the bounded real-model smoke**

Only after deterministic gates pass, run with the existing configured model:

```powershell
$env:AIP_REAL_MODEL = '1'
$env:AIP_REAL_MODEL_REF = 'deepseek-v4-flash'
go test ./internal/aip/e2e -run TestRealModelFirstSlice -count=1 -v
Remove-Item Env:AIP_REAL_MODEL
Remove-Item Env:AIP_REAL_MODEL_REF
```

Expected: pass and write a receipt under the existing external evidence root.
The task, timeout, tool set, receipt schema, and cost accounting remain
unchanged, so the default model-call count should not increase. Do not print or
store an API key.

- [ ] **Step 4: Measure the migration instead of narrating it**

Run:

```powershell
git diff --numstat 6a60e0761e664be39180bff9156a6e745d1730f5..HEAD
git log --oneline 6a60e0761e664be39180bff9156a6e745d1730f5..HEAD
rg -n "execution/reasonix|execution\.Runtime|Runtime:" internal/aip cmd/aip
git status --short
```

Expected:

- old whole-runtime search has no output;
- no production file adds a model call;
- deleted production adapter lines are recorded;
- exactly one concrete Engine is reachable from `cmd/aip` and `TurnHost`;
- worktree is clean before documentation edits.

- [ ] **Step 5: Write the Stage 1 evidence report**

Create `docs/aip/AIP_CAPABILITY_RECOMPOSITION_STAGE1_RESULT.zh-CN.md`. Use this
fixed structure, but write command outcomes only after observing them:

```markdown
# AIP Capability Recomposition Stage 1 Result

## Scope

This stage transferred direct execution composition only. It did not migrate
terminal, Git, MCP/plugins, artifacts, concurrency, Desktop, or product identity.

## Owner Transfer

State that `execution.Runtime`, `execution/reasonix.Runtime`, and
`host.Dependencies.Runtime` were replaced by `execution.Engine`. List the
retained provider, Session, Agent Loop, Registry, file tools, Authority Gate,
and event sink implementations. State whether the old package and interface
were actually deleted.

## Behavior Evidence

For every focused, repeated, A-H, vet, and full-repository command, record the
exact command, exit code, pass/fail/skip counts available in output, and any
failure attribution. Do not collapse environmental failures into a green
claim.

## Dependency Evidence

Record the exact zero-match searches for the whole Runtime type and
transitional package. Record the `go list` or Scenario H result that proves
forbidden product packages are absent from the shipped dependency graph.

## Real-Model Evidence

Record the configured model reference, outcome, call count, token totals,
reported cost and currency, and absolute external receipt path. Label a skipped
or failed smoke exactly as such.

## Code Delta

Report production lines added and deleted from the baseline diff, the observed
default model-call change, and the number of reachable production owners for
execution composition.

## Remaining Work

- Terminal, Sandbox consumption, and Git recomposition are not started.
- MCP/plugins are not started.
- Continuity, diagnosis, artifacts, concurrency, product shells, and identity
  remain later ledger rows.
```

If any gate fails, say `not completed`, preserve the evidence, and do not mark
the ledger row closed.

- [ ] **Step 6: Update historical design records only after all gates pass**

In the migration ledger, change the current-state entry for direct execution
composition from transitional to closed and cite the three implementation
commits plus the evidence report. Do not mark terminal, Git, MCP/plugins,
artifacts, concurrency, UI, or identity rows complete.

In the first-slice spec, add a dated note that its Runtime adapter was retired
by Stage 1 and that the behavior tests now run through the concrete AIP Engine
with provider-level substitution.

- [ ] **Step 7: Commit the verified record**

```powershell
git add docs/aip/AIP_CAPABILITY_RECOMPOSITION_STAGE1_RESULT.zh-CN.md docs/superpowers/specs/2026-09-02-aip-clean-core-capability-migration.md docs/superpowers/specs/2026-09-02-aip-clean-core-first-vertical-slice.md
git commit -m "docs(aip): record direct engine owner transfer"
git status --short --branch
```

Expected: clean `aip-clean-core-design` worktree.

## Final Acceptance

Do not call Stage 1 complete unless all of the following are true:

- `host.TurnHost` depends on `*execution.Engine`, not a whole Runtime port.
- `cmd/aip` constructs the Engine from explicit interaction and execution
  providers.
- `internal/aip/execution/reasonix` no longer exists.
- `execution.Runtime` no longer exists.
- provider-level mocks drive deterministic tests through the real low-level
  Agent Loop and tool registry.
- worker prose and tool order cannot change AIP outcome facts.
- denied writes produce capability-request evidence without widening Authority.
- A-H ownership scenarios pass.
- no extra default model call was added.
- deterministic, dependency, vet, and paid-smoke evidence is recorded honestly.
- no later migration row is claimed complete.
