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
	envelope, err := authorityEnvelopeFromRequest(root, "From zero, create an experiment under experiments/memory_run/. Do not read archive.")
	if err != nil {
		t.Fatal(err)
	}
	if !authorityAllowsPath(envelope, "experiments/memory_run/train.py", envelope.CreateRoots) {
		t.Fatal("new experiment path was not authorized")
	}
	if authorityAllowsPath(envelope, "archive/old.py", envelope.ReadRoots) {
		t.Fatal("denied archive path was authorized")
	}
	if authorityAllowsPath(envelope, "experiments/previous/train.py", envelope.ReadRoots) {
		t.Fatal("old experiment path was authorized")
	}
	for _, denied := range envelope.DeniedRoots {
		if strings.Contains(denied, "previous") {
			t.Fatalf("old experiment name leaked into authority envelope: %#v", envelope.DeniedRoots)
		}
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range metadata.Snapshot.Files {
		if file.Path == "archive/old.py" || strings.HasPrefix(file.Path, "experiments/") {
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

	restricted, err := authorityEnvelopeFromRequest(root, "aip authority deny roots: checkpoints")
	if err != nil {
		t.Fatal(err)
	}
	if authorityAllowsPath(restricted, "checkpoints/model.ckpt.json", restricted.CreateRoots) {
		t.Fatalf("explicit checkpoint restriction was ignored: %#v", restricted)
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
	envelope, err := authorityEnvelopeFromRequest(root, "Create a new experiment under experiments/new_run/ from scratch")
	if err != nil {
		t.Fatal(err)
	}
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
	envelope := contract.AuthorityEnvelope{ReadRoots: []string{"."}}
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

func TestUnittestDiscoveryCommandAuthorizesOneDeterministicGreenfieldVerifierTest(t *testing.T) {
	root := t.TempDir()
	envelope := contract.AuthorityEnvelope{CreateRoots: []string{"."}, DeniedRoots: []string{"private"}}
	commands := []aipruntime.CommandSpec{
		{ID: "discover", Command: "python -m unittest discover -s tests -p test_*.py"},
		{ID: "wrong-pattern", Command: "python -m unittest discover -s specs -p spec_*.py"},
		{ID: "denied-root", Command: "python -m unittest discover -s private/tests -p test_*.py"},
	}
	if got, want := verifierTestPathsFromStaticCommands(root, envelope, commands), []string{"tests/test_aip_acceptance.py"}; !slices.Equal(got, want) {
		t.Fatalf("static verifier discovery paths = %#v, want %#v", got, want)
	}
}

func TestDirectGreenfieldMethodScopeUsesExplicitFilesAndCommand(t *testing.T) {
	draft := contract.IntentDraft{RawRequest: "在当前项目根目录从零创建 `temperature_tools.py`、`test_temperature_tools.py` 和 `README.md`；实际运行 `python -m pytest -q`。"}
	proposal, commands, ok := directGreenfieldMethodScopeProposal(draft)
	if !ok {
		t.Fatal("explicit create-only request did not produce a direct method scope")
	}
	if got, want := strings.Join(proposal.CreatePaths, ","), "README.md,temperature_tools.py,test_temperature_tools.py"; got != want {
		t.Fatalf("create paths = %q, want %q", got, want)
	}
	if proposal.Reason == "" || len(commands) != 1 || commands[0].Command != "python -m pytest -q" {
		t.Fatalf("proposal=%+v commands=%+v", proposal, commands)
	}
	assessment := assessTaskAssurance(draft.RawRequest, draft, contract.ScopeProposal{CreatePaths: proposal.CreatePaths}, commands)
	assurance, err := assessment.Vector.MinimumAssurance()
	if err != nil {
		t.Fatal(err)
	}
	if methodSupportRequired(draft.RawRequest, scope.RouteDecision{Kind: scope.RouteExecute}, assurance) {
		t.Fatalf("clear greenfield request unnecessarily activated L2: %+v", assessment)
	}
}

func TestDirectGreenfieldMethodScopeRejectsUnclearOrEscapingPaths(t *testing.T) {
	for _, request := range []string{
		"从零做一个 Python 工程，之后再决定文件和测试命令。",
		"创建 `../outside.py` 并运行 `python -m pytest -q`。",
	} {
		if _, _, ok := directGreenfieldMethodScopeProposal(contract.IntentDraft{RawRequest: request}); ok {
			t.Fatalf("unsafe or underspecified request was treated as direct greenfield scope: %q", request)
		}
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

func TestDirectoryAuthorizedCreateScopeDoesNotBecomeHighRiskFromFileCountAlone(t *testing.T) {
	envelope := contract.AuthorityEnvelope{
		CreateRoots: []string{"experiments/memory_run"},
		DeniedRoots: []string{"archive", "checkpoints"},
	}
	proposal := contract.ScopeProposal{
		Risk:           contract.ScopeHigh,
		BlockedReasons: []string{"more_than_8_write_paths"},
		CreatePaths: []string{
			"experiments/memory_run/__init__.py",
			"experiments/memory_run/agent.py",
			"experiments/memory_run/config.py",
			"experiments/memory_run/memory.py",
			"experiments/memory_run/model.py",
			"experiments/memory_run/platform.py",
			"experiments/memory_run/processes.py",
			"experiments/memory_run/schema.py",
			"experiments/memory_run/train.py",
		},
	}

	got := applyDirectoryAuthorityRisk(proposal, envelope)
	if got.Risk != contract.ScopeMedium || len(got.BlockedReasons) != 0 {
		t.Fatalf("proposal = %+v, want bounded medium-risk create scope", got)
	}
}

func TestDirectoryAuthorizedFinalScopeCanBeApproved(t *testing.T) {
	envelope := contract.AuthorityEnvelope{CreateRoots: []string{"experiments/memory_run"}}
	proposal := contract.ScopeProposal{
		Version:        contract.Version,
		ID:             "scope-l2-method",
		SnapshotSHA256: "snapshot",
		Risk:           contract.ScopeHigh,
		BlockedReasons: []string{"more_than_8_write_paths"},
		CreatePaths: []string{
			"experiments/memory_run/__init__.py",
			"experiments/memory_run/agent.py",
			"experiments/memory_run/config.py",
			"experiments/memory_run/memory.py",
			"experiments/memory_run/model.py",
			"experiments/memory_run/platform.py",
			"experiments/memory_run/processes.py",
			"experiments/memory_run/schema.py",
			"experiments/memory_run/train.py",
		},
	}

	approvedProposal, approval, err := approveScopeWithinAuthority(proposal, envelope, "authority-envelope", "nonce")
	if err != nil {
		t.Fatalf("final directory-authorized scope was rejected: %v", err)
	}
	if approvedProposal.Risk != contract.ScopeMedium || !approval.Approved {
		t.Fatalf("proposal = %+v, approval = %+v", approvedProposal, approval)
	}
}

func TestDirectoryAuthorityRiskDoesNotRelaxExistingWritesOrOtherBlockers(t *testing.T) {
	envelope := contract.AuthorityEnvelope{CreateRoots: []string{"experiments/memory_run"}}
	tests := []contract.ScopeProposal{
		{
			Risk: contract.ScopeHigh, BlockedReasons: []string{"more_than_8_write_paths"},
			WritePaths:  []string{"experiments/memory_run/existing.py"},
			CreatePaths: []string{"experiments/memory_run/new.py"},
		},
		{
			Risk: contract.ScopeHigh, BlockedReasons: []string{"more_than_8_write_paths", "network_publish"},
			CreatePaths: []string{"experiments/memory_run/new.py"},
		},
		{
			Risk: contract.ScopeHigh, BlockedReasons: []string{"more_than_8_write_paths"},
			CreatePaths: []string{"src/outside.py"},
		},
	}
	for i, proposal := range tests {
		got := applyDirectoryAuthorityRisk(proposal, envelope)
		if got.Risk != contract.ScopeHigh || len(got.BlockedReasons) == 0 {
			t.Fatalf("case %d proposal = %+v, high-risk boundary was relaxed", i, got)
		}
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
	envelope, err := authorityEnvelopeFromRequest(root, "修复重试计算，不要读取 archive")
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	discovery, err := discoveryFromAuthorityEnvelope(root, envelope, metadata)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(discovery.Candidate.WritePaths, ","), "src/retry.go") || !strings.Contains(strings.Join(discovery.Candidate.WritePaths, ","), "src/parser.go") {
		t.Fatalf("directory authority did not expose source candidates: %#v", discovery.Candidate.WritePaths)
	}
	if strings.Contains(strings.Join(discovery.Candidate.ReadPaths, ","), "archive/") {
		t.Fatalf("denied archive leaked into workspace projection: %#v", discovery.Candidate.ReadPaths)
	}
	proposal, err := scope.Propose(discovery.Trusted, discovery.Candidate)
	if err != nil {
		t.Fatal(err)
	}
	proposal = applyDirectoryAuthorityRisk(proposal, envelope)
	if proposal.Risk == contract.ScopeHigh {
		t.Fatalf("directory-authorized existing source scope stayed blocked: %#v", proposal)
	}
}

func TestDirectMethodScopeProposalHandlesNamedDocumentLiteralReplacementWithoutL2(t *testing.T) {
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
	methodScope, ok := directMethodScopeProposal(metadata, draft)
	if !ok {
		t.Fatal("named README literal replacement should use the direct A1 path")
	}
	if got := strings.Join(methodScope.WritePaths, ","); got != "README.md" {
		t.Fatalf("direct write paths = %q, want README.md", got)
	}
	if len(methodScope.VerificationCommands) != 1 {
		t.Fatalf("direct document scope must synthesize one mechanical verifier: %#v", methodScope)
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
	if methodSupportRequired(draft.RawRequest, scope.RouteDecision{Kind: scope.RouteExecute}, assurance) {
		t.Fatal("clear named README edit unnecessarily activated L2")
	}
}

func TestDirectMethodScopeProposalUsesBoundedIdeaBriefHintsForNaturalTextEdit(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Example\n\nThis is teh only intentional typo.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	draft := contract.IntentDraft{
		RawRequest: "README 里 teh 写错了，帮我改好。我现在只想快速知道最后怎么样。",
		Goal:       "修正 README.md 中的拼写错误",
	}
	envelope, err := authorityEnvelopeFromRequest(root, draft.RawRequest)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	methodScope, ok := directMethodScopeProposal(metadata, draft,
		`修正 README.md 中的拼写错误 "teh" 为 "the"。`,
		`README.md 第 3 行的 'teh' 被改为 'the'。`,
	)
	if !ok {
		t.Fatal("bounded IdeaBrief literals should enable the existing direct mechanical verifier")
	}
	if got := strings.Join(methodScope.WritePaths, ","); got != "README.md" {
		t.Fatalf("direct write paths = %q, want README.md", got)
	}
	if len(methodScope.VerificationCommands) != 1 {
		t.Fatalf("direct natural-language edit must synthesize one verifier: %#v", methodScope)
	}
}

func TestDirectMethodScopeProposalRejectsAmbiguousIdeaBriefLiterals(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("teh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	draft := contract.IntentDraft{RawRequest: "README 里有个字写错了，帮我改好。", Goal: "修正 README.md"}
	envelope, err := authorityEnvelopeFromRequest(root, draft.RawRequest)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := directMethodScopeProposal(metadata, draft, `可能把 "teh" 改成 "the" 或 "tech"`); ok {
		t.Fatal("ambiguous model hints must not create a direct mechanical method scope")
	}
}

func TestMethodVerificationHintsUseAcceptanceRequirementsNotDescriptiveSummary(t *testing.T) {
	brief := contract.IdeaBrief{
		IntentSummary: `修正 README.md 第 3 行 "This is teh only intentional typo." 里的 "teh" 为 "the"。`,
		Requirements: []string{
			`README.md 第 3 行中的 "teh" 被改为 "the"，全仓库不再出现单词 "teh"`,
			`除该拼写外 README.md 其余内容保持不变`,
		},
	}
	got := methodVerificationHints(brief)
	if len(got) != 2 || got[0] != brief.Requirements[0] || got[1] != brief.Requirements[1] {
		t.Fatalf("method verification hints = %#v, want requirements only", got)
	}
}
