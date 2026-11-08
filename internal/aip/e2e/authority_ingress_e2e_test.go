package e2e_test

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func customSelection(scope authority.Scope) authority.Selection {
	return authority.Selection{Profile: authority.Custom, Custom: &scope}
}

func runScope(workspace string, additionalReadRoots ...string) authority.Selection {
	return customSelection(rawRunScope(workspace, additionalReadRoots...))
}

func rawRunScope(workspace string, additionalReadRoots ...string) authority.Scope {
	roots := append([]string{workspace}, additionalReadRoots...)
	return authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       roots,
		DisclosureRoots: roots,
	}
}

func inputScope(workspace string, inputs ...string) authority.Selection {
	return customSelection(authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{workspace},
		ReadFiles:       append([]string(nil), inputs...),
		DisclosureRoots: []string{workspace},
		DisclosureFiles: append([]string(nil), inputs...),
	})
}

func TestNewRunWithoutExplicitAuthorityStopsBeforePublication(t *testing.T) {
	source := copyFixture(t)
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update it.", Contract: &draft}},
		Engine:  mustEngine(t, testutil.NewMock("must-not-run")), Diagnoser: rejectingDiagnoser{}, Harness: unusedHarness{},
		Store: state.NewStore(stateRoot), WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(),
		OutcomeGovernor: outcome.NewGovernor(), CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source}); err == nil {
		t.Fatal("new Run accepted missing explicit Authority")
	}
	assertDirectoryEmpty(t, stateRoot)
	assertDirectoryEmpty(t, candidateRoot)
}

func TestNewRunWithoutExplicitWorkspaceStopsBeforePublication(t *testing.T) {
	currentDirectory, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update it.", Contract: &draft}},
		Engine:  mustEngine(t, testutil.NewMock("must-not-run")), Diagnoser: rejectingDiagnoser{}, Harness: unusedHarness{},
		Store: state.NewStore(stateRoot), WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(),
		OutcomeGovernor: outcome.NewGovernor(), CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Enable export.", Authority: runScope(currentDirectory),
	})
	if err == nil {
		t.Fatal("new Run silently treated the process directory as its workspace")
	}
	assertDirectoryEmpty(t, stateRoot)
	assertDirectoryEmpty(t, candidateRoot)
}

func TestUnapprovedTaskInputStopsBeforePublication(t *testing.T) {
	source := copyFixture(t)
	externalInput := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(externalInput, []byte("enable export"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	draft := work.ContractDraft{Goal: "apply the supplied brief", ObservableResults: []string{"export is enabled"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will use the supplied brief.", Contract: &draft}},
		Engine:  mustEngine(t, testutil.NewMock("must-not-run")), Diagnoser: rejectingDiagnoser{}, Harness: unusedHarness{},
		Store: state.NewStore(stateRoot), WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(),
		OutcomeGovernor: outcome.NewGovernor(), CandidateRoot: candidateRoot,
		Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Apply this brief.", Workspace: source,
		Inputs:    []work.InputSpec{{Path: externalInput}},
		Authority: runScope(source),
	})
	if err == nil {
		t.Fatal("new Run accepted a task input without exact local-read Authority")
	}
	assertDirectoryEmpty(t, stateRoot)
	assertDirectoryEmpty(t, candidateRoot)
}

func TestExplicitExternalInputFileIsUsableByRun(t *testing.T) {
	source := copyFixture(t)
	externalRoot := t.TempDir()
	externalInput := filepath.Join(externalRoot, "brief.txt")
	sibling := filepath.Join(externalRoot, "private.txt")
	if err := os.WriteFile(externalInput, []byte("enable export to output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("not part of this task"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("external-input",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-external", Name: "read_file", Arguments: `{"path":` + quoted(externalInput) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-sibling", Name: "read_file", Arguments: `{"path":` + quoted(sibling) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-candidate", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{
		Goal: "apply the supplied brief", ObservableResults: []string{"export is enabled", "export directory is output"},
	}
	store := state.NewStore(t.TempDir())
	workGovernor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	outcomeGovernor := outcome.NewGovernor()
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will use the supplied brief.", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: store,
		WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Apply this brief.", Workspace: source,
		Inputs:    []work.InputSpec{{Path: externalInput, DisplayName: "Brief", MediaType: "text/plain"}},
		Authority: inputScope(source, externalInput),
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified {
		t.Fatalf("receipt = %+v requests=%+v", receipt, model.Requests())
	}
	grant, err := store.LoadAuthority(authorityGovernor, workGovernor, receipt.RunID)
	if err != nil || !grant.AllowsReadPath(externalInput) || !grant.AllowsDisclosurePath(externalInput) ||
		grant.AllowsReadPath(sibling) || grant.AllowsDisclosurePath(sibling) {
		t.Fatalf("external input Authority = %#v, %v", grant, err)
	}
	contract, err := store.LoadCurrentTaskContract(workGovernor, receipt.RunID)
	if err != nil || len(contract.Inputs()) != 1 || contract.Inputs()[0].Path != externalInput {
		t.Fatalf("persisted task inputs = %+v, %v", contract.Inputs(), err)
	}
	foundSiblingDenial := false
	for _, evidenceID := range receipt.EvidenceIDs {
		record, loadErr := store.LoadEvidence(outcomeGovernor, workGovernor, receipt.RunID, evidenceID)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if fact, ok := record.ExecutionFact(); ok && fact.CapabilityRequest != nil {
			if fact.CapabilityRequest.Path == sibling {
				foundSiblingDenial = true
				continue
			}
			t.Fatalf("unexpected input denial: %+v", fact.CapabilityRequest)
		}
	}
	if !foundSiblingDenial {
		t.Fatal("unlisted sibling did not produce an Authority denial")
	}
}

func TestAuthorizedExternalDOCXIsMaterializedInsideOneAIPRun(t *testing.T) {
	source := copyFixture(t)
	docxPath := filepath.Join(t.TempDir(), "requirements.docx")
	writeTaskDOCX(t, docxPath, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>Enable export to output</w:t></w:r></w:p></w:body></w:document>`)
	model := testutil.NewMock("docx-input",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect-docx", Name: "inspect_artifact", Arguments: `{"path":` + quoted(docxPath) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-candidate", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		testutil.Turn{Text: "candidate prepared"},
	)
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "apply the supplied Word requirements", ObservableResults: []string{"export is enabled", "export directory is output"}}
	turnHost, err := host.New(host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will use the supplied requirements.", Contract: &draft}},
		Engine:  engine, Diagnoser: rejectingDiagnoser{}, Harness: newAppConfigHarness(t, source), Store: state.NewStore(t.TempDir()),
		WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Use this Word document.", Workspace: source,
		Inputs:    []work.InputSpec{{Path: docxPath, DisplayName: "Requirements", MediaType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}},
		Authority: inputScope(source, docxPath),
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified {
		t.Fatalf("DOCX receipt = %+v requests=%+v", receipt, model.Requests())
	}
	requests := model.Requests()
	if len(requests) < 2 {
		t.Fatalf("provider requests = %d", len(requests))
	}
	toolMessage := requests[1].Messages[len(requests[1].Messages)-1]
	if toolMessage.Role != provider.RoleTool || !strings.Contains(toolMessage.Content, "Enable export to output") {
		t.Fatalf("DOCX tool message = %+v", toolMessage)
	}
}

func TestIndependentVerificationReadsAuthorizedPDFWithoutProcessAuthority(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	source := copyFixture(t)
	path := filepath.Join(t.TempDir(), "requirements.pdf")
	writeTextPDF(t, path, "Enable export to output - pdf-reference-291")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checker := testutil.NewMock("independent-pdf-checker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "pdf", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "config", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "finish", Name: "aip_submit_inspection", Arguments: `{"findings":[{"id":"enabled","condition":"export is enabled","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The PDF requirement and actual candidate configuration agree.","observation_ids":["pdf","config"]},{"id":"directory","condition":"export directory is output","status":"pass","unverified_parts":[],"scope":"artifact","explanation":"The observed output setting matches the PDF requirement.","observation_ids":["pdf","config"]}]}`}}},
	)
	harness, err := outcome.NewInspectionHarness(checker)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "apply the supplied requirements", ObservableResults: []string{"export is enabled", "export directory is output"}}
	turnHost, err := host.New(host.Dependencies{
		Decider:   fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Apply the supplied requirements.", Contract: &draft}},
		Engine:    newScriptedEngine(t, engineScript{Content: correctConfig, WorkerMessage: "Configuration prepared."}),
		Diagnoser: rejectingDiagnoser{}, Harness: harness, Store: state.NewStore(t.TempDir()),
		WorkGovernor: work.NewGovernor(), AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := inputScope(source, path)
	for _, capability := range scope.Custom.Capabilities {
		if capability == authority.ExecuteLocalProcess {
			t.Fatal("fixture accidentally grants process execution")
		}
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Apply this PDF requirement.", Workspace: source, Inputs: []work.InputSpec{{Path: path}}, Authority: scope})
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Verification != outcome.Verified {
		t.Fatalf("PDF verification=%+v, %v", receipt, err)
	}
	requests := checker.Requests()
	if len(requests) != 3 || !requestContains(requests[1], "pdf-reference-291") || !requestContains(requests[1], "AIP native PDF reader") {
		t.Fatalf("independent reader did not receive PDF facts: %+v", requests)
	}
	for _, request := range requests {
		for _, tool := range request.Tools {
			if tool.Name == "bash" {
				t.Fatal("PDF reading enabled process execution")
			}
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("verification changed its PDF reference")
	}
}

func writeTaskDOCX(t *testing.T, path, documentXML string) {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	part, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(documentXML)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
