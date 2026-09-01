package graph

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

func testTask() FrozenTask {
	return FrozenTask{
		Goal:               "add a safe button",
		Requirements:       []string{"button is visible"},
		ObservableOutcomes: []string{"user can see the button"},
	}
}

func testExecution() ExecutionContract {
	return ExecutionContract{Acceptance: []AcceptanceItem{{ID: "a1", Requirement: "button is visible", Kind: "test", Expected: "visible"}}}
}

func testTemplate() GraphTemplate {
	return GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "inspect", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "inspect", ForbiddenPowers: []string{"write-production"}}},
		{ID: "builder", Kind: NodeBuilder, Role: RoleBuilder, Contract: PromptContract{Role: RoleBuilder, OutputSchema: "patch", ForbiddenPowers: []string{"modify-acceptance", "declare-success"}}},
		{ID: "harness", Kind: NodeHarness, Role: RoleHarness, Contract: PromptContract{Role: RoleHarness, OutputSchema: "receipt", ForbiddenPowers: []string{"modify-task"}}},
		{ID: "checker", Kind: NodeChecker, Role: RoleChecker, Contract: PromptContract{Role: RoleChecker, OutputSchema: "review", ForbiddenPowers: []string{"write-production"}}},
	}, Edges: []Edge{{From: "inspect", To: "builder"}, {From: "builder", To: "harness"}, {From: "harness", To: "checker"}}}
}

func TestCompileIsDeterministic(t *testing.T) {
	a, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash != b.Hash || a.TaskHash != b.TaskHash {
		t.Fatalf("hash drift: %s/%s vs %s/%s", a.Hash, a.TaskHash, b.Hash, b.TaskHash)
	}
}

func TestHashesSeparateTemplateTaskAndExecutionIdentity(t *testing.T) {
	taskA := testTask()
	taskB := taskA
	taskB.RevisionHash = "revision-2"
	a, err := Compile(testTemplate(), taskA, testExecution())
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile(testTemplate(), taskB, testExecution())
	if err != nil {
		t.Fatal(err)
	}
	if a.TemplateHash == "" || a.FrozenTaskHash == "" || a.ExecutionHash == "" {
		t.Fatalf("missing graph identities: %#v", a)
	}
	if a.TemplateHash != b.TemplateHash {
		t.Fatal("task revision changed template hash")
	}
	if a.FrozenTaskHash != b.FrozenTaskHash {
		t.Fatal("revision changed frozen user semantics")
	}
	if a.ExecutionHash == b.ExecutionHash {
		t.Fatal("task revision did not invalidate execution identity")
	}
	tpl := testTemplate()
	tpl.Nodes[0].Contract.OutputSchema = "different"
	c, err := Compile(tpl, taskA, testExecution())
	if err != nil {
		t.Fatal(err)
	}
	if a.TemplateHash == c.TemplateHash || a.ExecutionHash == c.ExecutionHash {
		t.Fatal("template change did not invalidate graph identity")
	}
}

func TestFrozenTaskHashIgnoresAuditOnlyTaskAndDecisionDetails(t *testing.T) {
	first := testTask()
	first.TaskID = "idea-guided"
	first.Decisions = []Decision{{
		Question: "unknown-boundary", Choice: "advice only; do not delete files",
		Alternatives: []string{"advice only", "stop"}, Reason: "user chose safe behavior",
		Consequences: []string{"no filesystem changes"}, Risks: []string{"model may misunderstand"},
		EvidenceIDs: []string{"file_advisor.py: explanatory model output"},
	}}
	first.RevisionHash = HashTaskSemantics(first)

	second := first
	second.TaskID = "idea-foundational"
	second.Decisions[0].Alternatives = []string{"describe a choice", "pause"}
	second.Decisions[0].Reason = "different explanation depth"
	second.Decisions[0].Consequences = []string{"same safety outcome with different wording"}
	second.Decisions[0].Risks = []string{"different model explanation"}
	second.Decisions[0].EvidenceIDs = []string{"file_advisor.py", "test_file_advisor.py"}
	second.RevisionHash = HashTaskSemantics(second)

	if got, want := HashTaskSemantics(second), HashTaskSemantics(first); got != want {
		t.Fatalf("audit-only detail changed frozen semantics: %s != %s", got, want)
	}
	compiledFirst, err := Compile(testTemplate(), first, testExecution())
	if err != nil {
		t.Fatal(err)
	}
	compiledSecond, err := Compile(testTemplate(), second, testExecution())
	if err != nil {
		t.Fatal(err)
	}
	if compiledFirst.FrozenTaskHash != compiledSecond.FrozenTaskHash {
		t.Fatal("equivalent task expressions produced different frozen task hashes")
	}
}

func TestGraphStartsAtRequestAndSealsOnlyAfterFreeze(t *testing.T) {
	seed, err := Start(testTemplate(), GraphSeed{Request: "fix parser", WorkspaceRoot: "C:/fixture", Route: "programming"})
	if err != nil {
		t.Fatal(err)
	}
	if seed.RequestHash == "" || seed.Sealed || seed.FrozenTaskHash != "" {
		t.Fatalf("request graph was prematurely sealed: %#v", seed)
	}
	sealed, err := Seal(seed, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	if !sealed.Sealed || sealed.RequestHash != seed.RequestHash || sealed.FrozenTaskHash == "" || sealed.ExecutionHash == "" {
		t.Fatalf("freeze did not seal request graph: %#v", sealed)
	}
}

func TestTaskAndAcceptanceFreezeHaveIndependentIdentity(t *testing.T) {
	started, err := Start(testTemplate(), GraphSeed{Request: "fix parser"})
	if err != nil {
		t.Fatal(err)
	}
	task := testTask()
	taskFrozen, err := FreezeTask(started, task)
	if err != nil {
		t.Fatal(err)
	}
	if !taskFrozen.TaskFrozen || taskFrozen.AcceptanceFrozen || taskFrozen.TaskSemanticHash == "" {
		t.Fatalf("unexpected task freeze state: %#v", taskFrozen)
	}

	changedAcceptance := testExecution()
	changedAcceptance.Acceptance = []AcceptanceItem{{
		ID: "a1", Requirement: "button is visible", Kind: "test", Expected: "visible with accessible name",
	}}
	if got, want := HashTaskSemantics(task), taskFrozen.TaskSemanticHash; got != want {
		t.Fatalf("acceptance changed task semantics: got %s want %s", got, want)
	}
	sealed, err := FreezeAcceptance(taskFrozen, task, changedAcceptance)
	if err != nil {
		t.Fatal(err)
	}
	if !sealed.AcceptanceFrozen || !sealed.Sealed || sealed.AcceptanceHash == "" || sealed.ExecutionHash == "" {
		t.Fatalf("unexpected acceptance freeze state: %#v", sealed)
	}
}

func TestAcceptanceFreezeRejectsTaskSemanticDrift(t *testing.T) {
	started, err := Start(testTemplate(), GraphSeed{Request: "fix parser"})
	if err != nil {
		t.Fatal(err)
	}
	taskFrozen, err := FreezeTask(started, testTask())
	if err != nil {
		t.Fatal(err)
	}
	changed := testTask()
	changed.Requirements = []string{"button is visible", "button is keyboard accessible"}
	changedExecution := testExecution()
	changedExecution.Acceptance = append(changedExecution.Acceptance, AcceptanceItem{
		ID: "a2", Requirement: "button is keyboard accessible", Kind: "test", Expected: "keyboard accessible",
	})
	if _, err := FreezeAcceptance(taskFrozen, changed, changedExecution); err == nil || !strings.Contains(err.Error(), "task semantics changed") {
		t.Fatalf("expected semantic drift rejection, got %v", err)
	}
}

func TestResumeRejectsFrozenTaskRevisionChange(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	changed := testTask()
	changed.RevisionHash = "new-revision"
	if err := ValidateResume(instance, changed, testExecution()); err == nil {
		t.Fatal("expected revision change to invalidate graph resume")
	}
}

func TestRunnerBlocksWorkBeforeAcceptanceFreeze(t *testing.T) {
	instance, err := Start(testTemplate(), GraphSeed{Request: "fix parser"})
	if err != nil {
		t.Fatal(err)
	}
	instance, err = FreezeTask(instance, testTask())
	if err != nil {
		t.Fatal(err)
	}
	instance.State["inspect"] = GraphState{Status: Passed}
	exec := &testExecutor{}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err == nil || !strings.Contains(err.Error(), "acceptance is not frozen") {
		t.Fatalf("expected acceptance gate, got %v", err)
	}
	if len(exec.seen) != 0 || result.State["builder"].Status != Blocked {
		t.Fatalf("work ran before acceptance freeze: seen=%v state=%#v", exec.seen, result.State["builder"])
	}
}

func TestRunUntilSchedulesDependenciesRatherThanHostSelectingThem(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{}
	result, err := (Runner{Executor: exec}).RunUntil(context.Background(), instance, "harness")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"inspect", "builder", "harness"}
	if len(exec.seen) != len(want) {
		t.Fatalf("RunUntil scheduled %v, want %v", exec.seen, want)
	}
	for index := range want {
		if exec.seen[index] != want[index] {
			t.Fatalf("RunUntil scheduled %v, want %v", exec.seen, want)
		}
	}
	if result.State["checker"].Status != Pending {
		t.Fatalf("RunUntil advanced beyond checkpoint: %#v", result.State["checker"])
	}
}

func TestRejectsUnboundedCycleAndInvalidAuthority(t *testing.T) {
	tpl := testTemplate()
	tpl.Edges = append(tpl.Edges, Edge{From: "checker", To: "inspect"})
	if err := ValidateTemplate(tpl); err == nil || !strings.Contains(err.Error(), "unbounded") {
		t.Fatalf("expected cycle rejection, got %v", err)
	}
	tpl = testTemplate()
	tpl.Nodes[1].Role = RoleChecker
	if err := ValidateTemplate(tpl); err == nil {
		t.Fatal("expected builder role rejection")
	}
}

func TestDeltaCannotAddAuthorityNode(t *testing.T) {
	_, err := ApplyDelta(testTemplate(), GraphDelta{RequestedBy: RoleAligner, Reason: "need another check", AddNodes: []NodeTemplate{{ID: "h2", Kind: NodeHarness, Role: RoleHarness, Contract: PromptContract{Role: RoleHarness, OutputSchema: "receipt", ForbiddenPowers: []string{"modify-task"}}}}})
	if err == nil || !strings.Contains(err.Error(), "authority") {
		t.Fatalf("expected authority rejection, got %v", err)
	}
}

func TestDeltaCannotAddWorkerNode(t *testing.T) {
	_, err := ApplyDelta(testTemplate(), GraphDelta{RequestedBy: RoleAligner, Reason: "skip verifier", AddNodes: []NodeTemplate{{ID: "b2", Kind: NodeBuilder, Role: RoleBuilder, Contract: PromptContract{Role: RoleBuilder, OutputSchema: "patch", ForbiddenPowers: []string{"modify-acceptance", "declare-success"}}}}})
	if err == nil || !strings.Contains(err.Error(), "work node") {
		t.Fatalf("expected worker rejection, got %v", err)
	}
}

func TestDeltaCannotSpliceReflectionIntoHostChain(t *testing.T) {
	_, err := ApplyDelta(testTemplate(), GraphDelta{
		RequestedBy: RoleCritic,
		Reason:      "counterexample branch",
		AddNodes: []NodeTemplate{{
			ID:       "counterexample",
			Kind:     NodeAlternative,
			Role:     RoleAligner,
			Contract: PromptContract{Role: RoleAligner, OutputSchema: "alternative", ForbiddenPowers: []string{"modify-task"}},
		}},
		AddEdges: []Edge{{From: "counterexample", To: "deliver"}},
	})
	if err == nil {
		t.Fatal("expected host-chain splice to be rejected")
	}
}

type testExecutor struct {
	mu      sync.Mutex
	seen    []string
	fail    string
	signals map[string]string
	running string
}

func (e *testExecutor) Execute(_ context.Context, n NodeTemplate, _ GraphInstance) (NodeReceipt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, n.ID)
	if n.ID == e.fail {
		return NodeReceipt{NodeID: n.ID, Role: n.Role, Status: Failed}, errors.New("fixture failure")
	}
	if n.ID == e.running {
		return NodeReceipt{NodeID: n.ID, Role: n.Role, Status: Running}, nil
	}
	return NodeReceipt{NodeID: n.ID, Role: n.Role, Status: Passed, Signals: e.signals}, nil
}

func TestRunnerHonorsTopologicalOrderAndStopsOnFailure(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{fail: "builder"}
	_, err = (Runner{Executor: exec}).Run(context.Background(), instance)
	if err == nil {
		t.Fatal("expected failure")
	}
	if len(exec.seen) != 2 || exec.seen[0] != "inspect" || exec.seen[1] != "builder" {
		t.Fatalf("unexpected execution: %#v", exec.seen)
	}
}

func TestRunnerCanAdvanceOneHostSelectedNode(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{}
	runner := Runner{Executor: exec}
	beforeHash := instance.Hash
	if _, err := runner.RunNode(context.Background(), instance, "builder"); err == nil {
		t.Fatal("runner allowed builder before inspect")
	}
	instance, err = runner.RunNode(context.Background(), instance, "inspect")
	if err != nil {
		t.Fatal(err)
	}
	if instance.State["inspect"].Status != Passed || instance.State["builder"].Status != Pending {
		t.Fatalf("single-node advancement changed unrelated state: %#v", instance.State)
	}
	if instance.Hash == beforeHash {
		t.Fatal("graph state changed without refreshing instance hash")
	}
	instance, err = runner.RunNode(context.Background(), instance, "builder")
	if err != nil {
		t.Fatal(err)
	}
	if len(exec.seen) != 2 || exec.seen[0] != "inspect" || exec.seen[1] != "builder" {
		t.Fatalf("unexpected selected execution: %#v", exec.seen)
	}
}

func TestRunnerRunsParallelNodesAndJoins(t *testing.T) {
	tpl := testTemplate()
	tpl.Nodes = append(tpl.Nodes,
		NodeTemplate{ID: "check-a", Kind: NodeVerifier, Role: RoleVerifier, ParallelKey: "checks", Contract: PromptContract{Role: RoleVerifier, OutputSchema: "case", ForbiddenPowers: []string{"modify-task"}}},
		NodeTemplate{ID: "check-b", Kind: NodeCritic, Role: RoleCritic, ParallelKey: "checks", Contract: PromptContract{Role: RoleCritic, OutputSchema: "counterexample", ForbiddenPowers: []string{"modify-task"}}},
	)
	tpl.Edges = append(tpl.Edges, Edge{From: "inspect", To: "check-a"}, Edge{From: "inspect", To: "check-b"}, Edge{From: "check-a", To: "builder"}, Edge{From: "check-b", To: "builder"})
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	if result.State["checker"].Status != Passed {
		t.Fatalf("join did not complete: %#v", result.State)
	}
}

func TestRunnerSkipsInactiveConditionalBranch(t *testing.T) {
	tpl := testTemplate()
	tpl.Nodes = append(tpl.Nodes, NodeTemplate{ID: "optional", Kind: NodeResearch, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "research", ForbiddenPowers: []string{"modify-task"}}})
	tpl.Edges = append(tpl.Edges, Edge{From: "inspect", To: "optional", Condition: "complex"})
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{signals: map[string]string{"complex": "false"}}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	if result.State["optional"].Status != Skipped {
		t.Fatalf("conditional node was not skipped: %#v", result.State["optional"])
	}
}

func TestRunnerStopsBoundedLoopAtLimit(t *testing.T) {
	tpl := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "inspect", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "inspect", ForbiddenPowers: []string{"write-production"}}},
		{ID: "diagnose", Kind: NodeDiagnose, Role: RoleAligner, Loop: &LoopPolicy{MaxIterations: 2}, Contract: PromptContract{Role: RoleAligner, OutputSchema: "diagnosis", ForbiddenPowers: []string{"modify-task"}}},
	}, Edges: []Edge{{From: "inspect", To: "diagnose"}}}
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &testExecutor{running: "diagnose"}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err == nil {
		t.Fatal("expected bounded loop to stop")
	}
	if result.State["diagnose"].Status != Blocked || result.State["diagnose"].Iterations != 2 {
		t.Fatalf("unexpected loop state: %#v", result.State["diagnose"])
	}
}

func TestRunnerPersistsEachRunningLoopIteration(t *testing.T) {
	tpl := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "inspect", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "inspect", ForbiddenPowers: []string{"write-production"}}},
		{ID: "guidance", Kind: NodeGuidance, Role: RoleAligner, Loop: &LoopPolicy{MaxIterations: 2}, Contract: PromptContract{Role: RoleAligner, OutputSchema: "decision", ForbiddenPowers: []string{"modify-task"}}},
	}, Edges: []Edge{{From: "inspect", To: "guidance"}}}
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	seenIterations := map[int]bool{}
	_, err = (Runner{
		Executor: &testExecutor{running: "guidance"},
		OnState: func(state GraphInstance) error {
			node := state.State["guidance"]
			if node.Status == Running {
				seenIterations[node.Iterations] = true
			}
			return nil
		},
	}).Run(context.Background(), instance)
	if err == nil {
		t.Fatal("expected bounded guidance loop to stop")
	}
	if !seenIterations[1] || !seenIterations[2] {
		t.Fatalf("running iterations were not persisted independently: %#v", seenIterations)
	}
}

type repairLoopExecutor struct {
	builderCalls int
	harnessCalls int
	checkerCalls int
}

func (e *repairLoopExecutor) Execute(_ context.Context, node NodeTemplate, _ GraphInstance) (NodeReceipt, error) {
	receipt := NodeReceipt{NodeID: node.ID, Role: node.Role, Status: Passed}
	switch node.Kind {
	case NodeBuilder:
		e.builderCalls++
	case NodeHarness:
		e.harnessCalls++
		if e.harnessCalls == 1 {
			receipt.Signals = map[string]string{"repair": "true"}
		} else {
			receipt.Signals = map[string]string{"verified": "true"}
		}
	case NodeChecker:
		e.checkerCalls++
		receipt.Signals = map[string]string{"checker_passed": "true"}
	}
	return receipt, nil
}

func TestRunnerUsesMechanicalRepairLoopBeforeChecker(t *testing.T) {
	tpl := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "builder", Kind: NodeBuilder, Role: RoleBuilder, Loop: &LoopPolicy{MaxIterations: 3}, Contract: PromptContract{Role: RoleBuilder, OutputSchema: "patch"}},
		{ID: "harness", Kind: NodeHarness, Role: RoleHarness, Contract: PromptContract{Role: RoleHarness, OutputSchema: "receipt"}},
		{ID: "checker", Kind: NodeChecker, Role: RoleChecker, Contract: PromptContract{Role: RoleChecker, OutputSchema: "review"}},
	}, Edges: []Edge{
		{From: "builder", To: "harness"},
		{From: "harness", To: "builder", Condition: "repair", Loop: true},
		{From: "harness", To: "checker", Condition: "verified"},
	}}
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &repairLoopExecutor{}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	if exec.builderCalls != 2 || exec.harnessCalls != 2 || exec.checkerCalls != 1 {
		t.Fatalf("unexpected phase calls: builder=%d harness=%d checker=%d", exec.builderCalls, exec.harnessCalls, exec.checkerCalls)
	}
	if result.State["builder"].Iterations != 2 || result.State["checker"].Status != Passed {
		t.Fatalf("unexpected repair loop state: %#v", result.State)
	}
}

type inactiveTargetLoopExecutor struct {
	targetCalls  int
	checkerCalls int
}

func (e *inactiveTargetLoopExecutor) Execute(_ context.Context, node NodeTemplate, _ GraphInstance) (NodeReceipt, error) {
	receipt := NodeReceipt{NodeID: node.ID, Role: node.Role, Status: Passed}
	switch node.ID {
	case "entry":
		receipt.Signals = map[string]string{"direct": "false", "checker": "true"}
	case "target":
		e.targetCalls++
		receipt.Signals = map[string]string{"continue": "true"}
	case "checker":
		e.checkerCalls++
		if e.checkerCalls == 1 {
			receipt.Signals = map[string]string{"repair": "true"}
		}
	}
	return receipt, nil
}

func TestRunnerLoopEdgeActivatesPreviouslyInactiveTarget(t *testing.T) {
	tpl := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "entry", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "entry"}},
		{ID: "target", Kind: NodeOutcomeCritic, Role: RoleCritic, Loop: &LoopPolicy{MaxIterations: 2}, EventOnly: true, Contract: PromptContract{Role: RoleCritic, OutputSchema: "critic"}},
		{ID: "checker", Kind: NodeChecker, Role: RoleChecker, Contract: PromptContract{Role: RoleChecker, OutputSchema: "review"}},
	}, Edges: []Edge{
		{From: "entry", To: "checker", Condition: "checker"},
		{From: "target", To: "checker", Condition: "continue"},
		{From: "checker", To: "target", Condition: "repair", Loop: true},
	}}
	instance, err := Compile(tpl, testTask(), testExecution())
	if err != nil {
		t.Fatal(err)
	}
	exec := &inactiveTargetLoopExecutor{}
	result, err := (Runner{Executor: exec}).Run(context.Background(), instance)
	if err != nil {
		t.Fatal(err)
	}
	if exec.targetCalls != 1 || exec.checkerCalls != 2 {
		t.Fatalf("loop edge did not activate its inactive target: target=%d checker=%d", exec.targetCalls, exec.checkerCalls)
	}
	if result.State["target"].Iterations != 1 || result.State["checker"].Iterations != 2 {
		t.Fatalf("unexpected loop state: %#v", result.State)
	}
}

func TestEventOnlyNodesRequireTrustedBoundedActivation(t *testing.T) {
	tpl := GraphTemplate{Version: "aip-graph-v1", Nodes: []NodeTemplate{
		{ID: "entry", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "entry"}},
		{ID: "event", Kind: NodeOutcomeInspect, Role: RoleHarness, EventOnly: true, Contract: PromptContract{Role: RoleHarness, OutputSchema: "inspection"}},
	}, Edges: []Edge{{From: "entry", To: "event"}}}
	if err := ValidateTemplate(tpl); err == nil {
		t.Fatal("event-only node accepted an unbounded normal edge")
	}

	_, err := ApplyDelta(testTemplate(), GraphDelta{
		RequestedBy: RoleAligner,
		Reason:      "attempt to add a dormant host node",
		AddNodes: []NodeTemplate{{
			ID: "model-event", Kind: NodeResearch, Role: RoleAligner, EventOnly: true,
			Loop: &LoopPolicy{MaxIterations: 1}, Contract: PromptContract{Role: RoleAligner, OutputSchema: "research"},
		}},
	})
	if err == nil {
		t.Fatal("model delta added a host-owned event-only node")
	}
}

func TestEvidenceAndContextIsolation(t *testing.T) {
	g := NewEvidenceGraph()
	if err := g.Add(Evidence{ID: "f1", Kind: EvidenceFact, Summary: "baseline", Source: "harness"}); err != nil {
		t.Fatal(err)
	}
	if err := g.Add(Evidence{ID: "hidden", Kind: EvidenceArtifact, Summary: "secret overlay", Source: "critic"}); err != nil {
		t.Fatal(err)
	}
	view, err := BuildContext(RoleBuilder, Guided, testTask(), g, PromptContract{Role: RoleBuilder, VisibleEvidence: []string{"f1"}, HiddenEvidenceIDs: []string{"hidden"}, OutputSchema: "patch", ForbiddenPowers: []string{"modify-acceptance", "declare-success"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Evidence) != 1 || view.Evidence[0].ID != "f1" {
		t.Fatalf("hidden evidence leaked: %#v", view.Evidence)
	}
	if err := ValidateCapability(CapabilityCandidate{ID: "x", Source: SourceSkill, Repository: "https://github.com/example/x", Commit: "abc", SHA256: strings.Repeat("a", 64), License: "MIT", Policy: AutoReadOnly}); err != nil {
		t.Fatal(err)
	}
	if got := AcquirePolicy(CapabilityCandidate{ID: "x", Source: SourceMCP, Repository: "r", Commit: "c", SHA256: "h", License: "MIT", Permissions: []string{"secret"}}); got != RequiresUser {
		t.Fatalf("got %q", got)
	}
	if err := (CapabilityAcquisitionGraph{Candidate: CapabilityCandidate{ID: "x", Source: SourceSkill, Repository: "r", Commit: "c", SHA256: strings.Repeat("b", 64), License: "MIT", Policy: AutoReadOnly}, Stage: CapabilityPreflight, ToolchainDir: "isolated/x"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCapabilityPreflightIsMetadataOnlyAndRequiresPolicyMatch(t *testing.T) {
	candidate := CapabilityCandidate{ID: "read-only-skill", Source: SourceSkill, Repository: "https://github.com/example/skill", Commit: "abc", SHA256: strings.Repeat("c", 64), License: "MIT", Policy: AutoReadOnly}
	preflight, err := PreflightCapability(candidate, "D:/AIP/.toolchains/read-only-skill")
	if err != nil {
		t.Fatal(err)
	}
	if preflight.Stage != CapabilityPreflight || preflight.Receipt == nil || preflight.Receipt.Enabled {
		t.Fatalf("preflight unexpectedly enabled capability: %#v", preflight)
	}
	if !slices.Contains(preflight.Receipt.Observed, "no-download-or-install-performed") {
		t.Fatalf("preflight did not record non-mutation: %#v", preflight.Receipt)
	}
	candidate.Policy = PreflightMCP
	if _, err := PreflightCapability(candidate, "D:/AIP/.toolchains/read-only-skill"); err == nil {
		t.Fatal("policy mismatch was accepted")
	}

	sensitive := CapabilityCandidate{ID: "external-writer", Source: SourceMCP, Repository: "https://github.com/example/mcp", Commit: "abc", SHA256: strings.Repeat("d", 64), License: "MIT", Permissions: []string{"external-write"}, Policy: RequiresUser}
	blocked, err := PreflightCapability(sensitive, "D:/AIP/.toolchains/external-writer")
	if err != nil {
		t.Fatal(err)
	}
	if blocked.Receipt.Failure != "user-confirmation-required" || blocked.Receipt.Enabled {
		t.Fatalf("sensitive candidate was not held for user confirmation: %#v", blocked.Receipt)
	}
}

func TestValidateCapabilityRejectsPlaceholderSHA256(t *testing.T) {
	candidate := CapabilityCandidate{ID: "bad-hash", Source: SourceSkill, Repository: "https://github.com/example/skill", Commit: "abc", SHA256: "not-a-sha256", License: "MIT", Policy: AutoReadOnly}
	if err := ValidateCapability(candidate); err == nil {
		t.Fatal("placeholder sha256 was accepted")
	}
}
