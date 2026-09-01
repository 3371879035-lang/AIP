package adapter

import (
	"errors"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestParseMethodGraphCandidateBuildsOnlyHostBoundedNodes(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":["compare existing pattern","minimize dependency risk"],"nodes":["generate-alternative","meta-check"],"reason":"novel external behavior"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 || result.Proposal.Alternatives != 2 {
		t.Fatalf("proposal = %+v", result.Proposal)
	}
	if len(result.Proposal.Delta.AddNodes) != 2 || len(result.Proposal.Delta.AddEdges) != 0 {
		t.Fatalf("method graph must contain host-bound nodes only: %+v", result.Proposal.Delta)
	}
	if result.Proposal.Delta.AddNodes[0].ID != "method-alternatives" || result.Proposal.Delta.AddNodes[1].Role != graph.RoleCritic {
		t.Fatalf("host did not assign stable node identity and role: %+v", result.Proposal.Delta.AddNodes)
	}
	if len(result.Plan.WorkPackages) != 1 || result.Plan.WorkPackages[0].Responsibility != graph.WorkL3 {
		t.Fatalf("legacy proposal did not receive a bounded implementation package: %+v", result.Plan)
	}
}

func TestParseMethodGraphCandidateAcceptsOneExplicitJSONFenceAfterRepairNote(t *testing.T) {
	raw := "The previous response had a trailing comma. I repaired only that formatting error.\n\n```json\n" +
		"{\"assurance\":\"A3\",\"alternatives\":[],\"nodes\":[],\"reason\":\"bounded repair\"}\n```"
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 || result.Plan.Reason != "bounded repair" {
		t.Fatalf("repaired fenced plan = %+v", result)
	}
}

func TestNormalizeJSONObjectRejectsMultipleFences(t *testing.T) {
	raw := "```json\n{\"reason\":\"first\"}\n```\n```json\n{\"reason\":\"second\"}\n```"
	if got := normalizeJSONObject(raw); got != raw {
		t.Fatalf("multiple fenced proposals were normalized: %q", got)
	}
}

func TestParseMethodGraphCandidateBuildsTaskSpecificWorkPackages(t *testing.T) {
	raw := `{
  "assurance":"A3",
  "alternatives":[],
  "nodes":[],
  "capability_need":"",
  "work_packages":[
    {"id":"inspect-api","goal":"inspect the existing API contract","responsibility":"research","expected_artifacts":["api-notes"],"verification_refs":["frozen-acceptance"],"parallel_group":"discovery"},
    {"id":"inspect-tests","goal":"inspect related public tests","responsibility":"critic","expected_artifacts":["test-notes"],"verification_refs":["frozen-acceptance"],"parallel_group":"discovery"},
    {"id":"implement","goal":"implement the frozen behavior","dependencies":["inspect-api","inspect-tests"],"responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]}
  ],
  "reason":"cross-file behavior needs bounded discovery"
}`
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Plan.WorkPackages) != 3 || result.Plan.Assurance != graph.AssuranceA3 {
		t.Fatalf("method plan = %+v", result.Plan)
	}
	bound := bindMethodPlan(result, graph.FrozenTask{Goal: "g", Requirements: []string{"r"}})
	if bound.Plan.TaskHash != graph.HashTaskSemantics(graph.FrozenTask{Goal: "g", Requirements: []string{"r"}}) {
		t.Fatalf("method plan was not bound to frozen semantics: %+v", bound.Plan)
	}
}

func TestParseMethodGraphCandidateAllowsReadOnlyResearchWithoutAcceptanceReference(t *testing.T) {
	raw := `{
  "assurance":"A3",
  "alternatives":[],
  "nodes":[],
  "scope":{"read_paths":["README.md"],"create_paths":["experiments/run/train.py"],"verification_commands":["python3.8 -m compileall experiments/run"],"reason":"bounded discovery and implementation"},
  "work_packages":[
    {"id":"research-memory-contract","goal":"derive the bounded memory record contract","responsibility":"research","context_refs":["frozen-task"],"expected_artifacts":["memory-contract"],"verification_refs":[]},
    {"id":"implement","goal":"implement the frozen behavior","dependencies":["research-memory-contract"],"responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]}
  ],
  "reason":"research must precede the bounded implementation"
}`
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Plan.WorkPackages) != 2 || result.Plan.WorkPackages[0].ID != "research-memory-contract" {
		t.Fatalf("read-only research package was not retained: %+v", result.Plan.WorkPackages)
	}
}

func TestParseMethodGraphCandidateClassifiesUnavailableL2ToolRequestForRepair(t *testing.T) {
	raw := `{
  "assurance":"A3",
  "alternatives":[],
  "nodes":[],
  "work_packages":[
    {"id":"runtime-probe","goal":"run python --version","responsibility":"L2","context_refs":["frozen-task"],"tool_requests":["run python --version"],"expected_artifacts":["runtime-notes"]},
    {"id":"implement","goal":"implement the frozen behavior","dependencies":["runtime-probe"],"responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]}
  ],
  "reason":"runtime needs checking"
}`
	_, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if !errors.Is(err, ErrMethodGraphFormat) || !strings.Contains(err.Error(), "unavailable tool") {
		t.Fatalf("unavailable L2 tool request error = %v, want repairable method graph format error", err)
	}
}

func TestParseMethodGraphCandidateRetainsL2MethodScopeProposal(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":[],"scope":{"read_paths":["README.md","src/app.py"],"create_paths":["experiments/run/train.py"],"verification_commands":["python -m unittest discover -s experiments/run"],"reason":"new task needs the documented entry point"},"reason":"new bounded experiment"}`, graph.TaskVector{Scope: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := contract.MethodScopeProposal{
		ReadPaths: []string{"README.md", "src/app.py"}, CreatePaths: []string{"experiments/run/train.py"},
		VerificationCommands: []string{"python -m unittest discover -s experiments/run"}, Reason: "new task needs the documented entry point",
	}
	if got := result.Scope; strings.Join(got.ReadPaths, "\x00") != strings.Join(want.ReadPaths, "\x00") || strings.Join(got.CreatePaths, "\x00") != strings.Join(want.CreatePaths, "\x00") || strings.Join(got.VerificationCommands, "\x00") != strings.Join(want.VerificationCommands, "\x00") || got.Reason != want.Reason {
		t.Fatalf("scope = %#v, want %#v", got, want)
	}
}

func TestNormalizeMethodScopeCommandIDsDropsUnregisteredAliasesWithStaticCommands(t *testing.T) {
	result, err := normalizeMethodScopeCommandIDs(MethodGraphResult{Scope: contract.MethodScopeProposal{
		CommandIDs: []string{"py38-compileall", "py38-direct-test"},
		VerificationCommands: []string{
			"python3.8 -m compileall experiments/run",
			"python3.8 experiments/run/tests/test_engine.py",
		},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Scope.CommandIDs) != 0 {
		t.Fatalf("unregistered command aliases were retained: %#v", result.Scope.CommandIDs)
	}
	if !result.Degraded || !strings.Contains(result.DegradationReason, "py38-compileall") {
		t.Fatalf("command alias normalization was not recorded: %+v", result)
	}
}

func TestNormalizeMethodScopeCommandIDsRejectsUnknownWithoutStaticFallback(t *testing.T) {
	_, err := normalizeMethodScopeCommandIDs(MethodGraphResult{Scope: contract.MethodScopeProposal{
		CommandIDs: []string{"py38-compileall"},
	}}, nil)
	if !errors.Is(err, ErrMethodGraphFormat) || !strings.Contains(err.Error(), "py38-compileall") {
		t.Fatalf("unknown command without a static fallback error = %v", err)
	}
}

func TestMethodScopeCommandIDInstructionsListHostAuthorizedIDs(t *testing.T) {
	withIDs := methodScopeCommandIDInstructions([]string{"go-test", "python-test"})
	if !strings.Contains(withIDs, `["go-test","python-test"]`) {
		t.Fatalf("authorized command IDs missing from planner instructions: %s", withIDs)
	}
	withoutIDs := methodScopeCommandIDInstructions(nil)
	if !strings.Contains(withoutIDs, "command_ids must be []") {
		t.Fatalf("empty command contract is ambiguous: %s", withoutIDs)
	}
}

func TestMethodScopeRejectsVerificationArgvSplitAcrossArrayEntries(t *testing.T) {
	raw := `{
  "assurance":"A3",
  "alternatives":[],
  "nodes":[],
  "capability_need":"",
  "scope":{
    "read_paths":["README.md"],
    "write_paths":[],
    "create_paths":["experiments/run/train.py"],
    "command_ids":[],
    "verification_commands":["python3.8","-m","compileall","experiments/run"],
    "reason":"compile the new experiment"
  },
  "work_packages":[],
  "reason":"bounded plan"
}`
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateMethodScopeRepresentation(result.Scope, []string{"README.md"}); !errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("split argv was silently reconstructed: scope=%#v err=%v", result.Scope, err)
	}
}

func TestParseMethodGraphCandidateDelegatesTerminalPostWriteCritic(t *testing.T) {
	raw := `{"assurance":"A3","alternatives":[],"nodes":[],"work_packages":[{"id":"implement","goal":"create the frozen files","responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]},{"id":"review-result","goal":"review implementation outcome","dependencies":["implement"],"responsibility":"critic","expected_artifacts":["review"],"verification_refs":["frozen-acceptance"]}],"reason":"implementation followed by review"}`
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Plan.WorkPackages) != 1 || result.Plan.WorkPackages[0].ID != "implement" {
		t.Fatalf("terminal post-write Critic was not delegated to the outer recovery graph: %+v", result.Plan.WorkPackages)
	}
	if !result.Degraded || !strings.Contains(result.DegradationReason, "review-result") {
		t.Fatalf("Host projection was not made auditable: %+v", result)
	}
}

func TestParseMethodGraphCandidateDelegatesTerminalVerificationAndDelivery(t *testing.T) {
	raw := `{"assurance":"A3","alternatives":[],"nodes":[],"work_packages":[{"id":"create-candidate","goal":"create the frozen files","responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["candidate-patch"],"verification_refs":["frozen-acceptance"]},{"id":"run-verification","goal":"run the frozen verification commands","dependencies":["create-candidate"],"responsibility":"L3","expected_artifacts":["command-results"],"verification_refs":["frozen-acceptance"]},{"id":"deliver-report","goal":"report verified results to the user","dependencies":["run-verification"],"responsibility":"L2","expected_artifacts":["delivery-report"],"verification_refs":["frozen-acceptance"]}],"reason":"implementation followed by Host-owned verification and delivery"}`
	result, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Plan.WorkPackages) != 1 || result.Plan.WorkPackages[0].ID != "create-candidate" {
		t.Fatalf("terminal Host-owned packages were not delegated: %+v", result.Plan.WorkPackages)
	}
	for _, id := range []string{"run-verification", "deliver-report"} {
		if !strings.Contains(result.DegradationReason, id) {
			t.Fatalf("delegation receipt omitted %q: %+v", id, result)
		}
	}
}

func TestParseMethodGraphCandidateRejectsInterleavedWriteCriticWrite(t *testing.T) {
	raw := `{"assurance":"A3","alternatives":[],"nodes":[],"work_packages":[{"id":"write-one","goal":"create part one","responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["part-one"],"verification_refs":["frozen-acceptance"]},{"id":"review-one","goal":"review part one","dependencies":["write-one"],"responsibility":"critic","expected_artifacts":["review"],"verification_refs":["frozen-acceptance"]},{"id":"write-two","goal":"change code after review","dependencies":["review-one"],"responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["part-two"],"verification_refs":["frozen-acceptance"]}],"reason":"interleaved writes"}`
	if _, err := parseMethodGraphCandidate(raw, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("unsupported L3-Critic-L3 interleaving was silently rewritten")
	}
}

func TestParseMethodGraphCandidateRejectsGovernanceOrParallelWrites(t *testing.T) {
	governance := `{"assurance":"A2","alternatives":[],"nodes":[],"work_packages":[{"id":"deliver","goal":"declare success","responsibility":"harness","expected_artifacts":["ready"],"verification_refs":["acceptance"]}],"reason":"bypass"}`
	if _, err := parseMethodGraphCandidate(governance, graph.TaskVector{Scope: 2}); err == nil {
		t.Fatal("governance work package was accepted")
	}
	parallelWrite := `{"assurance":"A2","alternatives":[],"nodes":[],"work_packages":[{"id":"write","goal":"write code","responsibility":"L3","write_scope_refs":["frozen-write-scope"],"expected_artifacts":["patch"],"verification_refs":["acceptance"],"parallel_group":"writers"}],"reason":"unsafe parallel write"}`
	if _, err := parseMethodGraphCandidate(parallelWrite, graph.TaskVector{Scope: 2}); err == nil {
		t.Fatal("parallel write package was accepted")
	}
}

func TestParseMethodGraphCandidateRejectsDowngradeAndUnsupportedNodes(t *testing.T) {
	if _, err := parseMethodGraphCandidate(`{"assurance":"A1","alternatives":[],"nodes":[],"reason":"too little"}`, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("planner downgraded the deterministic assurance floor")
	}
	if _, err := parseMethodGraphCandidate(`{"assurance":"A0","alternatives":[],"nodes":["builder"],"reason":"bypass"}`, graph.TaskVector{}); err == nil {
		t.Fatal("planner requested a work node")
	}
}

func TestParseMethodGraphCandidateCapsUnprovenA4Escalation(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A4","alternatives":[],"nodes":[],"reason":"novel but contained work"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 {
		t.Fatalf("planner assurance = %s, want host-capped A3", result.Proposal.Assurance)
	}
}

func TestParseMethodGraphCandidateTurnsCapabilityNeedIntoReadOnlyResearchNode(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"compare official GitHub documentation for a read-only dependency analyzer","reason":"current project evidence is insufficient"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.CapabilityNeed == "" || len(result.Proposal.Delta.AddNodes) != 1 {
		t.Fatalf("capability need did not create bounded research request: %+v", result)
	}
	node := result.Proposal.Delta.AddNodes[0]
	if node.Kind != graph.NodeResearch || node.Role != graph.RoleAligner || !contains(node.Contract.ForbiddenPowers, "install-capability") {
		t.Fatalf("capability request exceeded read-only boundary: %+v", node)
	}
}

func TestCompleteMethodGraphResultRetainsCapabilityNeed(t *testing.T) {
	planned, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"compare an official read-only analyzer","reason":"current evidence is insufficient"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	completed := completeMethodGraphResult(planned, "session.jsonl", "transcript")
	if completed.CapabilityNeed != planned.CapabilityNeed {
		t.Fatalf("capability need was dropped: got %q want %q", completed.CapabilityNeed, planned.CapabilityNeed)
	}
	if completed.SessionID != "session.jsonl" || completed.Transcript != "transcript" {
		t.Fatalf("session evidence was not attached: %+v", completed)
	}
}

func TestParseMethodGraphCandidateRejectsMultilineCapabilityNeed(t *testing.T) {
	if _, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"research this\nthen install it","reason":"evidence missing"}`, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("multiline capability need was accepted")
	}
}

func TestParseMethodGraphCandidateAcceptsOneFencedJSONObject(t *testing.T) {
	result, err := parseMethodGraphCandidate("```json\n{\"assurance\":\"A2\",\"alternatives\":[],\"nodes\":[],\"capability_need\":\"\",\"reason\":\"cross-file change\"}\n```", graph.TaskVector{Scope: 2})
	if err != nil || result.Proposal.Assurance != graph.AssuranceA2 {
		t.Fatalf("fenced method graph = %+v err=%v", result, err)
	}
}

func TestParseMethodGraphCandidateClassifiesOnlyJSONShapeAsFormatFailure(t *testing.T) {
	_, err := parseMethodGraphCandidate("The task needs a careful plan.", graph.TaskVector{Scope: 2})
	if !errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("plain prose error = %v, want method graph format classification", err)
	}

	_, err = parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":["builder"],"reason":"bypass"}`, graph.TaskVector{Scope: 2})
	if err == nil || errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("authority violation must remain a semantic hard failure: %v", err)
	}
}

func TestMethodGraphPromptStatesMechanicalAssuranceFloor(t *testing.T) {
	prompt, err := methodGraphPrompt(graph.FrozenTask{Goal: "g", Requirements: []string{"r"}}, graph.TaskVector{VerificationGap: 3}, contract.AuthorityEnvelope{ProjectRoot: ".", ReadRoots: []string{"."}, WriteRoots: []string{"src"}, CreateRoots: []string{"experiments"}})
	if err != nil || !strings.Contains(prompt, "minimum assurance is A4") {
		t.Fatalf("method graph prompt did not state assurance floor: %q err=%v", prompt, err)
	}
	if !strings.Contains(prompt, "must run before L3") || !strings.Contains(prompt, "outer Harness") || !strings.Contains(prompt, "L1") {
		t.Fatalf("method graph prompt omitted the pre/post implementation ownership boundary: %q", prompt)
	}
	if !strings.Contains(prompt, "authority_envelope") || !strings.Contains(prompt, "verification_commands") || !strings.Contains(prompt, "before L3 creates production files") {
		t.Fatalf("method graph prompt omitted the L2 method scope contract: %q", prompt)
	}
	if !strings.Contains(prompt, "L2, L3, and critic packages must use tool_requests:[]") || !strings.Contains(prompt, "path-free execution capability facts") || !strings.Contains(prompt, "probe a local runtime") {
		t.Fatalf("method graph prompt omitted the read-only tool boundary: %q", prompt)
	}
}

func TestMethodGraphPromptDoesNotAnchorAConcreteToolchain(t *testing.T) {
	prompt, err := methodGraphPrompt(
		graph.FrozenTask{Goal: "produce a local summary", Requirements: []string{"derive the result from project data"}},
		graph.TaskVector{VerificationGap: 2},
		contract.AuthorityEnvelope{ProjectRoot: ".", ReadRoots: []string{"."}, CreateRoots: []string{"output"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{
		"python3.8", "python -m", "node --", "npm ", "pnpm ", "go test",
	} {
		if strings.Contains(strings.ToLower(prompt), forbidden) {
			t.Fatalf("generic method prompt anchored concrete toolchain %q: %s", forbidden, prompt)
		}
	}
}

func TestMethodScopeRuntimeValidationUsesOnlyObservedCapabilities(t *testing.T) {
	tests := []struct {
		name       string
		executable string
		command    string
	}{
		{name: "python", executable: "python", command: "python verify.py"},
		{name: "node", executable: "node", command: "node verify.js"},
		{name: "go", executable: "go", command: "go test ./..."},
		{name: "pure-file", executable: "powershell", command: "powershell -File verify.ps1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			capabilities := aipruntime.ExecutionCapabilities{Version: aipruntime.ExecutionCapabilitiesVersion, AvailableExecutables: []string{test.executable}}
			scope := contract.MethodScopeProposal{VerificationCommands: []string{test.command}}
			if err := validateMethodScopeRuntime(scope, capabilities); err != nil {
				t.Fatalf("observed capability was rejected: %v", err)
			}
			if err := validateMethodScopeRuntime(scope, aipruntime.ExecutionCapabilities{Version: aipruntime.ExecutionCapabilitiesVersion, AvailableExecutables: []string{"different-tool"}}); !errors.Is(err, ErrMethodRuntimeUnavailable) {
				t.Fatalf("unobserved capability error = %v", err)
			}
		})
	}
}

func TestMethodGraphPromptProjectsCapabilitiesAsFactsNotExamples(t *testing.T) {
	prompt, err := methodGraphPromptWithInputs(
		graph.FrozenTask{Goal: "produce a local summary", Requirements: []string{"derive the result from project data"}},
		graph.TaskVector{VerificationGap: 2}, nil,
		aipruntime.ExecutionCapabilities{Version: aipruntime.ExecutionCapabilitiesVersion, AvailableExecutables: []string{"project-check"}},
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `"available_executables":["project-check"]`) {
		t.Fatalf("observed capability missing from prompt: %s", prompt)
	}
	for _, absent := range []string{"python3.8", "python -m", "go test", "node --"} {
		if strings.Contains(strings.ToLower(prompt), absent) {
			t.Fatalf("prompt invented capability example %q: %s", absent, prompt)
		}
	}
}

func TestParseMethodGraphCandidateAllowsExclusiveExecutionPrerequisite(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":[],"capability_need":"","execution_prerequisite":"the confirmed task requires a capability that is not available","scope":{},"work_packages":[],"reason":"no admissible method preserves the frozen task"}`, graph.TaskVector{Scope: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.ExecutionPrerequisite == "" || len(result.Plan.WorkPackages) != 0 {
		t.Fatalf("execution prerequisite = %#v", result)
	}
	_, err = parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":[],"execution_prerequisite":"missing capability","scope":{"read_paths":["README.md"]},"work_packages":[],"reason":"conflicting output"}`, graph.TaskVector{Scope: 2})
	if !errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("prerequisite with an execution scope was accepted: %v", err)
	}
}

func TestMethodGraphPromptIncludesAuthorizedExistingFileManifest(t *testing.T) {
	prompt, err := methodGraphPromptWithProjectPaths(
		graph.FrozenTask{Goal: "build a bounded experiment", Requirements: []string{"use the official API"}},
		graph.TaskVector{Novelty: 2},
		[]string{"README.md", "aiarena/1v1/actor/agent.py", "hok_env/hok/hok1v1/unit_test/test_env.py"},
		contract.AuthorityEnvelope{ProjectRoot: ".", ReadRoots: []string{"README.md", "aiarena", "hok_env"}, CreateRoots: []string{"experiments/new_run"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"authorized_existing_files", "aiarena/1v1/actor/agent.py", "never use directory roots or glob patterns"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("method graph prompt omitted %q: %s", want, prompt)
		}
	}
}

func TestValidateMethodScopeRepresentationRejectsGlobReadPaths(t *testing.T) {
	err := validateMethodScopeRepresentation(contract.MethodScopeProposal{
		ReadPaths:            []string{"README.md", "aiarena/**"},
		CreatePaths:          []string{"experiments/new_run/main.py"},
		VerificationCommands: []string{"python3.8 -m compileall experiments/new_run"},
		Reason:               "inspect the official implementation",
	}, []string{"README.md", "aiarena/1v1/actor/agent.py"})
	if !errors.Is(err, ErrMethodGraphFormat) || !strings.Contains(err.Error(), "exact file") {
		t.Fatalf("glob read path error = %v, want repairable exact-file failure", err)
	}
}

func TestValidateMethodScopeRepresentationRejectsCompoundVerificationCommand(t *testing.T) {
	err := validateMethodScopeRepresentation(contract.MethodScopeProposal{
		ReadPaths:            []string{"README.md"},
		CreatePaths:          []string{"experiments/new_run/main.py"},
		VerificationCommands: []string{"cd experiments/new_run && python3.8 -m unittest"},
		Reason:               "run the bounded verification",
	}, []string{"README.md"})
	if !errors.Is(err, ErrMethodGraphFormat) || !strings.Contains(err.Error(), "one static argv") {
		t.Fatalf("compound verification error = %v, want repairable static-command failure", err)
	}
}

func TestValidateMethodScopeRepresentationAllowsReadOnlyRuntimeScope(t *testing.T) {
	err := validateMethodScopeRepresentation(contract.MethodScopeProposal{
		ReadPaths:            []string{"README.md", "probe.py"},
		VerificationCommands: []string{"python probe.py"},
		Reason:               "run the existing local service probe without changing project files",
	}, []string{"README.md", "probe.py"})
	if err != nil {
		t.Fatalf("read-only runtime scope was rejected: %v", err)
	}
}

func TestValidateMethodScopeRepresentationRejectsUnanchoredReadOnlyScope(t *testing.T) {
	err := validateMethodScopeRepresentation(contract.MethodScopeProposal{
		VerificationCommands: []string{"python probe.py"},
		Reason:               "run an unspecified probe",
	}, []string{"README.md", "probe.py"})
	if !errors.Is(err, ErrMethodGraphFormat) || !strings.Contains(err.Error(), "read path") {
		t.Fatalf("unanchored read-only scope error = %v, want exact-read-path rejection", err)
	}
}

func TestParseMethodGraphCandidateBuildsReadOnlyRuntimePlanWithoutL3(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":[],"scope":{"read_paths":["README.md","probe.py"],"verification_commands":["python probe.py"],"reason":"run the existing probe"},"reason":"the task only runs an existing local probe"}`, graph.TaskVector{Scope: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Plan.ReadOnlyRuntime || len(result.Plan.WorkPackages) != 0 {
		t.Fatalf("read-only runtime plan = %#v", result.Plan)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
