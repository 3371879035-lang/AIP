package e2e_test

import (
	"context"
	"os"
	"path/filepath"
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

func runScope(workspace string, additionalReadRoots ...string) authority.Scope {
	roots := append([]string{workspace}, additionalReadRoots...)
	return authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       roots,
		DisclosureRoots: roots,
	}
}

func inputScope(workspace string, inputs ...string) authority.Scope {
	return authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{workspace},
		ReadFiles:       append([]string(nil), inputs...),
		DisclosureRoots: []string{workspace},
		DisclosureFiles: append([]string(nil), inputs...),
	}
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
		t.Fatalf("receipt = %+v", receipt)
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
