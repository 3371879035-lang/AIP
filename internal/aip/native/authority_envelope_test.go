package native

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/control"
)

func TestAuthorityEnvelopeLetsL2ChooseExactFilesInsideDirectoryAuthorization(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"README.md":                       "platform\n",
		"src/app.py":                      "def existing():\n    return 1\n",
		"archive/old.py":                  "do_not_read = True\n",
		"experiments/previous/train.py":   "old_experiment = True\n",
		"experiments/previous/checkpoint": "opaque-checkpoint\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envelope := testAuthorityEnvelope(t, root, func(value *contract.AuthorityEnvelope) {
		value.WriteRoots = []string{"experiments/memory_run"}
		value.CreateRoots = []string{"experiments/memory_run"}
		value.DeniedRoots = append(value.DeniedRoots, "archive", "experiments/previous")
	})
	if !authorityAllowsPath(envelope, "experiments/memory_run/train.py", envelope.CreateRoots) {
		t.Fatal("new experiment path was not authorized")
	}
	if authorityAllowsPath(envelope, "archive/old.py", envelope.ReadRoots) {
		t.Fatal("denied archive path was authorized")
	}
	if authorityAllowsPath(envelope, "experiments/previous/train.py", envelope.ReadRoots) {
		t.Fatal("old experiment path was authorized")
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range metadata.Snapshot.Files {
		if file.Path == "archive/old.py" || strings.HasPrefix(file.Path, "experiments/previous/") {
			t.Fatal("denied source entered metadata inspection")
		}
	}
	discovery, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"README.md", "src/app.py"}, CreatePaths: []string{"experiments/memory_run/train.py"},
		VerificationCommands: []string{"python -m unittest discover -s experiments/memory_run"}, Reason: "new experiment needs the documented platform entry point",
	}, metadata)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Candidate.CreatePaths) != 1 || discovery.Candidate.CreatePaths[0] != "experiments/memory_run/train.py" {
		t.Fatalf("candidate = %#v", discovery.Candidate)
	}
	if len(discovery.Commands) != 1 || discovery.Commands[0].ID != "method-verify-01" {
		t.Fatalf("commands = %#v", discovery.Commands)
	}
}

func TestExecutionWorkspaceIncludesAuthorizedProjectClosureBeyondExactMethodScope(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"go.mod":          "module example.com/project\n\ngo 1.23\n",
		"pkg/app.go":      "package pkg\n\nfunc Value() int { return 1 }\n",
		"pkg/app_test.go": "package pkg\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) {}\n",
		".env":            "SECRET=must-not-copy\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envelope := contract.AuthorityEnvelope{
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal, contract.AuthorityDiscloseModel,
			contract.AuthorityWriteWorkspace, contract.AuthorityExecuteProcess,
		},
		ReadRoots:  []string{"."},
		WriteRoots: []string{"."},
		DeniedRoots: []string{
			".env",
		},
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths:            []string{"pkg/app.go"},
		WritePaths:           []string{"pkg/app.go"},
		VerificationCommands: []string{"go test ./..."},
		Reason:               "change one package implementation while retaining project-level build context",
	}, metadata)
	if err != nil {
		t.Fatal(err)
	}

	workspace, err := prepareExecutionWorkspace(root, filepath.Join(t.TempDir(), "workspace"), envelope, metadata, discovery)
	if err != nil {
		t.Fatal(err)
	}
	for _, relative := range []string{"go.mod", "pkg/app.go", "pkg/app_test.go"} {
		if _, err := os.Stat(filepath.Join(workspace.Root, filepath.FromSlash(relative))); err != nil {
			t.Fatalf("authorized project closure omitted %s: %v", relative, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace.Root, ".env")); !os.IsNotExist(err) {
		t.Fatalf("denied credential file entered execution workspace: %v", err)
	}
	if got := strings.Join(discovery.Candidate.WritePaths, ","); got != "pkg/app.go" {
		t.Fatalf("materialization widened exact write scope: %q", got)
	}
}

func TestAuthorityEnvelopeAllowsCheckpointOutputsUnlessUserExplicitlyDeniesThem(t *testing.T) {
	root := t.TempDir()
	envelope, err := authorityEnvelopeFromRequest(root, "从零创建本地训练原型，必须保存并重载 checkpoint。")
	if err != nil {
		t.Fatal(err)
	}
	if !authorityAllowsPath(envelope, "checkpoints/model.ckpt.json", envelope.CreateRoots) {
		t.Fatalf("checkpoint output was blocked by default: %#v", envelope)
	}

	restricted := testAuthorityEnvelope(t, root, func(value *contract.AuthorityEnvelope) {
		value.DeniedRoots = append(value.DeniedRoots, "checkpoints")
	})
	if authorityAllowsPath(restricted, "checkpoints/model.ckpt.json", restricted.CreateRoots) {
		t.Fatalf("explicit checkpoint restriction was ignored: %#v", restricted)
	}
}

func TestAuthorityEnvelopeDoesNotTurnScenarioPhrasesIntoPermissionRules(t *testing.T) {
	root := t.TempDir()
	requests := []string{
		"Create a new experiment under experiments/new_run/ from scratch",
		"从零创建一个实验，只在新目录中写入",
		"I have a rough idea and want to explore it first",
	}
	for _, request := range requests {
		envelope, err := authorityEnvelopeFromRequest(root, request)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(envelope.WriteRoots, ","); got != "." {
			t.Fatalf("scenario prose %q rewrote write authority to %q", request, got)
		}
		if got := strings.Join(envelope.CreateRoots, ","); got != "." {
			t.Fatalf("scenario prose %q rewrote create authority to %q", request, got)
		}
	}
}

func TestMethodScopeRejectsDeniedAndOutOfRootPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "archive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "archive", "old.py"), []byte("pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := testAuthorityEnvelope(t, root, func(value *contract.AuthorityEnvelope) {
		value.WriteRoots = []string{"experiments/new_run"}
		value.CreateRoots = []string{"experiments/new_run"}
		value.DeniedRoots = append(value.DeniedRoots, "archive")
	})
	metadata, err := aipruntime.InspectProjectMetadata(root, envelope.DeniedRoots)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"archive/old.py"}, CreatePaths: []string{"experiments/new_run/main.py"},
		VerificationCommands: []string{"python -m unittest"}, Reason: "bad read",
	}, metadata); err == nil {
		t.Fatal("denied archive read was accepted")
	}
	if _, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"app.py"}, CreatePaths: []string{"src/main.py"},
		VerificationCommands: []string{"python -m unittest"}, Reason: "bad create root",
	}, metadata); err == nil {
		t.Fatal("out-of-root create was accepted")
	}
}

func TestMethodScopeAllowsCreateOnlyProjectWithoutReadingSourceFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "private.txt"), []byte("must not be inspected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := contract.AuthorityEnvelope{
		ReadRoots:   []string{"."},
		CreateRoots: []string{"."},
		DeniedRoots: []string{"private.txt"},
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, envelope.DeniedRoots)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		CreatePaths:          []string{"README.md", "temperature_tools.py", "test_temperature_tools.py"},
		VerificationCommands: []string{"python -m pytest -q"},
		Reason:               "all requested artifacts are new files inside the authorized root",
	}, metadata)
	if err != nil {
		t.Fatalf("create-only method scope was rejected: %v", err)
	}
	if len(discovery.Snapshot.Files) != 0 {
		t.Fatalf("create-only scope read source files: %#v", discovery.Snapshot.Files)
	}
	if len(discovery.Candidate.CreatePaths) != 3 {
		t.Fatalf("create paths = %#v", discovery.Candidate.CreatePaths)
	}
	if len(discovery.Commands) != 1 || discovery.Commands[0].Command != "python -m pytest -q" {
		t.Fatalf("commands = %#v", discovery.Commands)
	}
}

func TestMethodScopeAllowsReadOnlyExistingRuntimeProbe(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"README.md": "# Local service probe\n\nRun probe.py against the configured local service.\n",
		"probe.py":  "print('probe')\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envelope := contract.AuthorityEnvelope{
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal, contract.AuthorityDiscloseModel, contract.AuthorityExecuteProcess,
		},
		ReadRoots: []string{"."},
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths:            []string{"README.md", "probe.py"},
		VerificationCommands: []string{"python probe.py"},
		Reason:               "run the existing local service probe without changing project files",
	}, metadata)
	if err != nil {
		t.Fatalf("read-only probe scope was rejected: %v", err)
	}
	if len(discovery.Candidate.WritePaths) != 0 || len(discovery.Candidate.CreatePaths) != 0 {
		t.Fatalf("read-only probe unexpectedly gained write authority: %#v", discovery.Candidate)
	}
	paths := make([]string, 0, len(discovery.Snapshot.Files))
	for _, file := range discovery.Snapshot.Files {
		paths = append(paths, file.Path)
	}
	if got := strings.Join(paths, ","); got == "" || !strings.Contains(got, "probe.py") {
		t.Fatalf("read-only probe snapshot omitted declared evidence: %#v", discovery.Snapshot.Files)
	}
	if len(discovery.Commands) != 1 || discovery.Commands[0].Command != "python probe.py" {
		t.Fatalf("probe command = %#v", discovery.Commands)
	}
}

func TestReadRootCannotSubstituteForMissingLocalReadCapability(t *testing.T) {
	envelope := contract.AuthorityEnvelope{ReadRoots: []string{"."}}
	if authorityAllowsReadPath(envelope, "README.md") {
		t.Fatal("path metadata silently granted READ_LOCAL")
	}
}

func TestStaticVerificationCommandCanAuthorizeOnlyANewExactTestPath(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "existing_test.py"), []byte("# existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := contract.AuthorityEnvelope{
		CreateRoots: []string{"."},
		DeniedRoots: []string{"private"},
	}
	commands := []aipruntime.CommandSpec{
		{ID: "new-test", Command: "python test_image2pdf.py"},
		{ID: "existing-test", Command: "python existing_test.py"},
		{ID: "unsafe", Command: "python ../test_outside.py"},
		{ID: "not-test", Command: "python image2pdf.py"},
	}
	if got, want := verifierTestPathsFromStaticCommands(root, envelope, commands), []string{"test_image2pdf.py"}; !slices.Equal(got, want) {
		t.Fatalf("static verifier test paths = %#v, want %#v", got, want)
	}
}

func TestMethodScopeCommandsDoesNotUseALanguageAllowlist(t *testing.T) {
	commands, err := methodScopeCommands(contract.MethodScopeProposal{
		VerificationCommands: []string{"project-check --manifest verification.json"},
		Reason:               "use the task-local static verifier selected after capability discovery",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 || commands[0].Command != "project-check --manifest verification.json" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestMethodScopeAllowsPinnedPythonMinorVersion(t *testing.T) {
	commands, err := methodScopeCommands(contract.MethodScopeProposal{
		VerificationCommands: []string{"python3.8 -m compileall experiments/new_run"},
		Reason:               "compile the new experiment",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 || commands[0].Command != "python3.8 -m compileall experiments/new_run" {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestAuthorityProfilesDecideConfirmationPostureWithoutChangingHardRoots(t *testing.T) {
	proposal := contract.ScopeProposal{
		Risk: contract.ScopeLow, WritePaths: []string{"src/main.go"}, CommandIDs: []string{"test"},
	}
	if !authorityRequiresScopeDecision(contract.AuthorityProfileProtected, proposal) {
		t.Fatal("protected profile did not require a user decision")
	}
	if authorityRequiresScopeDecision(contract.AuthorityProfileAutomatic, proposal) {
		t.Fatal("automatic profile prompted for a low-risk in-authority action")
	}
	proposal.Risk = contract.ScopeHigh
	if !authorityRequiresScopeDecision(contract.AuthorityProfileAutomatic, proposal) {
		t.Fatal("automatic profile did not stop for high-impact facts")
	}
	if authorityRequiresScopeDecision(contract.AuthorityProfileFull, proposal) {
		t.Fatal("full-access profile recreated an ordinary approval gate")
	}
}

func TestStandardAuthorityProfilesCompileOneCompleteCapabilitySet(t *testing.T) {
	want := []contract.AuthorityCapability{
		contract.AuthorityReadLocal,
		contract.AuthorityDiscloseModel,
		contract.AuthoritySendNetwork,
		contract.AuthorityWriteWorkspace,
		contract.AuthorityExecuteProcess,
		contract.AuthorityUseCredential,
		contract.AuthorityExternalEffect,
	}
	for _, profile := range []contract.AuthorityProfile{
		contract.AuthorityProfileProtected,
		contract.AuthorityProfileAutomatic,
		contract.AuthorityProfileFull,
	} {
		envelope, err := authorityEnvelopeFromProfile(t.TempDir(), profile, nil)
		if err != nil {
			t.Fatalf("profile %q: %v", profile, err)
		}
		for _, capability := range want {
			if !contract.HasAuthorityCapability(envelope.Capabilities, capability) {
				t.Errorf("profile %q lost capability %q: %+v", profile, capability, envelope.Capabilities)
			}
		}
	}
}

func TestCustomAuthorityCanBeReadOnlyWithoutFakeWriteRoots(t *testing.T) {
	root := t.TempDir()
	envelope, err := normalizeAuthorityEnvelope(contract.AuthorityEnvelope{
		Profile: contract.AuthorityProfileCustom, ProjectRoot: root,
		Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal, contract.AuthorityDiscloseModel},
		ReadRoots:    []string{"."},
	})
	if err != nil {
		t.Fatalf("read-only custom Authority was rejected: %v", err)
	}
	if len(envelope.WriteRoots) != 0 || len(envelope.CreateRoots) != 0 {
		t.Fatalf("read-only custom Authority gained fake write roots: %+v", envelope)
	}
}

func TestAuthorityEnvelopeCanDriveClearExistingSourceTaskWithoutL2FileGuess(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"go.mod":            "module example.com/demo\n\ngo 1.26\n",
		"src/retry.go":      "package src\n",
		"src/parser.go":     "package src\n",
		"src/retry_test.go": "package src\n",
		"archive/old.go":    "package archive\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envelope := testAuthorityEnvelope(t, root, func(value *contract.AuthorityEnvelope) {
		value.DeniedRoots = append(value.DeniedRoots, "archive")
	})
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromAuthorityEnvelope(root, envelope, metadata)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Candidate.WritePaths)+len(discovery.Candidate.CreatePaths) != 0 {
		t.Fatalf("AIP froze model-selected implementation paths before execution: %#v", discovery.Candidate)
	}
	if strings.Contains(strings.Join(discovery.Candidate.ReadPaths, ","), "archive/") {
		t.Fatalf("denied archive leaked into workspace projection: %#v", discovery.Candidate.ReadPaths)
	}
	proposal, err := scope.Propose(discovery.Trusted, discovery.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	if proposal.Risk == contract.ScopeHigh {
		t.Fatalf("directory-authorized existing source scope stayed blocked: %#v", proposal)
	}
}

func TestAuthorityEnvelopeCanStartEmptyProjectWithoutExistingVerifier(t *testing.T) {
	root := t.TempDir()
	envelope := testAuthorityEnvelope(t, root, nil)
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromAuthorityEnvelope(root, envelope, metadata)
	if err != nil {
		t.Fatalf("directory authority should reach the Worker without guessed files or commands: %v", err)
	}
	if len(discovery.Commands) != 0 {
		t.Fatalf("empty project invented verification commands: %#v", discovery.Commands)
	}
	if len(discovery.Candidate.WritePaths)+len(discovery.Candidate.CreatePaths) != 0 {
		t.Fatalf("empty project froze implementation choices: %#v", discovery.Candidate)
	}
}

func TestAuthorityEnvelopeDoesNotPromoteDiscoveredCommandsIntoTaskVerification(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("project context\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := testAuthorityEnvelope(t, root, nil)
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	metadata.Commands = []aipruntime.CommandSpec{{
		ID: "historical-check", Command: "unavailable-runtime --verify legacy-output",
	}}

	discovery, err := discoveryFromAuthorityEnvelope(root, envelope, metadata)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Commands) != 0 || len(discovery.Candidate.CommandIDs) != 0 || len(discovery.Trusted.Commands) != 0 {
		t.Fatalf("project command candidates became task verification authority: discovery=%#v", discovery)
	}
}

func TestAcceptanceWithoutExistingCommandsProducesManualCandidateContract(t *testing.T) {
	draft := contract.NormalizeIntentDraft(contract.IntentDraft{
		Version: contract.Version,
		ID:      "intent-manual-candidate",
		Goal:    "produce the requested project result",
		ObservableOutcomes: []string{
			"the requested result exists in the candidate workspace",
		},
		Requirements: []contract.IntentRequirement{{
			ID: "req-001", Description: "produce the requested project result",
		}},
	})
	bundle, err := acceptanceFromIntent(draft, contract.ScopeProposal{Version: contract.Version}, nil)
	if err != nil {
		t.Fatalf("missing pre-existing verifier must defer verification instead of blocking execution: %v", err)
	}
	if len(bundle.Criteria) != 1 || bundle.Criteria[0].Kind != "manual" || bundle.Criteria[0].CommandID != "" {
		t.Fatalf("manual candidate acceptance = %#v", bundle.Criteria)
	}
}

func testAuthorityEnvelope(t *testing.T, root string, mutate func(*contract.AuthorityEnvelope)) contract.AuthorityEnvelope {
	t.Helper()
	envelope, err := authorityEnvelopeFromProfile(root, contract.AuthorityProfileAutomatic, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&envelope)
	}
	envelope, err = normalizeAuthorityEnvelope(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

func TestAuthorityForReadOnlyRunRemovesMutationWithoutChoosingRuntime(t *testing.T) {
	envelope, err := authorityEnvelopeFromProfile(t.TempDir(), contract.AuthorityProfileFull, nil)
	if err != nil {
		t.Fatal(err)
	}
	runRequired, stateChangeRequired := true, false
	narrowed, err := authorityForIdeaBrief(envelope, contract.IdeaBrief{
		RunRequired: &runRequired, StateChangeRequired: &stateChangeRequired,
	})
	if err != nil {
		t.Fatal(err)
	}
	if contract.HasAuthorityCapability(narrowed.Capabilities, contract.AuthorityWriteWorkspace) || len(narrowed.WriteRoots) != 0 || len(narrowed.CreateRoots) != 0 {
		t.Fatalf("read-only Run retained mutation authority: %+v", narrowed)
	}
	for _, capability := range []contract.AuthorityCapability{
		contract.AuthorityReadLocal, contract.AuthorityDiscloseModel, contract.AuthorityExecuteProcess,
	} {
		if !contract.HasAuthorityCapability(narrowed.Capabilities, capability) {
			t.Fatalf("read-only Run lost generic capability %q: %+v", capability, narrowed)
		}
	}
}

func TestDirectMethodScopeProposalRequiresAProjectOwnedVerifier(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Example\n\nThis is teh only intentional typo.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	draft := contract.IntentDraft{RawRequest: "把 README 里的 `teh` 改成 `the`。", Goal: "把 README 里的 teh 改成 the", Requirements: []contract.IntentRequirement{{ID: "req-001", Description: "把 README 里的 teh 改成 the"}}}
	envelope, err := authorityEnvelopeFromRequest(root, draft.RawRequest)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := directMethodScopeProposal(metadata, draft); ok {
		t.Fatal("named document edit synthesized an implementation-specific verifier")
	}
	metadata.Commands = []aipruntime.CommandSpec{{ID: "project-check", Command: "project-check README.md"}}
	methodScope, ok := directMethodScopeProposal(metadata, draft)
	if !ok {
		t.Fatal("project-owned verifier did not permit the exact direct scope")
	}
	if got := strings.Join(methodScope.WritePaths, ","); got != "README.md" {
		t.Fatalf("direct write paths = %q, want README.md", got)
	}
	if len(methodScope.VerificationCommands) != 0 || !slices.Equal(methodScope.CommandIDs, []string{"project-check"}) {
		t.Fatalf("direct document scope did not retain only the project-owned verifier: %#v", methodScope)
	}
	discovery, err := discoveryFromMethodScope(root, envelope, methodScope, metadata)
	if err != nil {
		t.Fatalf("direct document scope was not materializable: %v", err)
	}
	assessment := assessTaskAssurance(draft.RawRequest, draft, contract.ScopeProposal{ReadPaths: methodScope.ReadPaths, WritePaths: methodScope.WritePaths}, discovery.Commands)
	assurance, err := assessment.Vector.MinimumAssurance()
	if err != nil {
		t.Fatal(err)
	}
	if assurance != graph.AssuranceA1 {
		t.Fatalf("README typo assurance = %s, want A1 (%+v)", assurance, assessment)
	}
	if methodSupportRequired(control.AIPModeNormal, scope.RouteDecision{Kind: scope.RouteExecute}) {
		t.Fatal("clear named README edit unnecessarily activated L2")
	}
}
