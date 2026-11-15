package authority_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

func TestCapabilitiesDoNotImplyOneAnother(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	governor := authority.NewGovernor()
	readOnly, err := governor.NewGrant(authority.GrantSpec{
		ID: "authority-1", RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{root},
	})
	if err != nil {
		t.Fatalf("NewGrant: %v", err)
	}
	if !readOnly.Allows(authority.ReadLocal) {
		t.Fatal("READ_LOCAL missing")
	}
	for _, denied := range []authority.Capability{
		authority.DiscloseToModel, authority.SendToNetwork, authority.WriteOrDelete,
		authority.UseCredential, authority.ExternalEffect, authority.ExecuteLocalProcess,
		authority.UnconfinedHostProcess,
	} {
		if readOnly.Allows(denied) {
			t.Fatalf("READ_LOCAL implied %s", denied)
		}
	}

	disclosure, err := governor.NewGrant(authority.GrantSpec{
		ID: "authority-2", RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []authority.Capability{authority.DiscloseToModel}, DisclosureRoots: []string{root},
	})
	if err != nil {
		t.Fatalf("NewGrant: %v", err)
	}
	if disclosure.Allows(authority.SendToNetwork) {
		t.Fatal("DISCLOSE_TO_MODEL implied SEND_TO_NETWORK")
	}
}

func TestUnconfinedHostProcessRequiresExplicitProcessAuthorityAndSurvivesRestore(t *testing.T) {
	run := newRun(t, "authority-1", t.TempDir())
	governor := authority.NewGovernor()
	if _, err := governor.NewGrant(authority.GrantSpec{
		ID: "authority-1", RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []authority.Capability{authority.UnconfinedHostProcess},
	}); err == nil {
		t.Fatal("unconfined host process was accepted without local process Authority")
	}
	grant, err := governor.NewGrant(authority.GrantSpec{
		ID: "authority-1", RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []authority.Capability{authority.ExecuteLocalProcess, authority.UnconfinedHostProcess},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreGrant(data)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.Allows(authority.ExecuteLocalProcess) || !restored.Allows(authority.UnconfinedHostProcess) {
		t.Fatalf("restored process Authority = %v", restored.Capabilities())
	}
}

func TestRunGrantBindsExplicitScopeToCandidate(t *testing.T) {
	readRoot := t.TempDir()
	writeRoot := t.TempDir()
	run := newRun(t, "authority-1", writeRoot)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{readRoot},
		DisclosureRoots: []string{readRoot},
	})
	if err != nil {
		t.Fatalf("NewRunGrant: %v", err)
	}
	for _, allowed := range []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete} {
		if !grant.Allows(allowed) {
			t.Fatalf("missing capability %s", allowed)
		}
	}
	for _, denied := range []authority.Capability{authority.SendToNetwork, authority.UseCredential, authority.ExternalEffect} {
		if grant.Allows(denied) {
			t.Fatalf("first-slice grant unexpectedly allows %s", denied)
		}
	}
	if !grant.AllowsReadPath(filepath.Join(readRoot, "input.txt")) {
		t.Fatal("read root rejected")
	}
	if !grant.AllowsDisclosurePath(filepath.Join(readRoot, "input.txt")) {
		t.Fatal("disclosure root rejected")
	}
	if !grant.AllowsReadPath(filepath.Join(writeRoot, "candidate.txt")) {
		t.Fatal("isolated candidate workspace is not readable by its Worker")
	}
	if !grant.AllowsDisclosurePath(filepath.Join(writeRoot, "candidate.txt")) {
		t.Fatal("isolated candidate workspace cannot be disclosed to its Worker model")
	}
	if !grant.AllowsWritePath(filepath.Join(writeRoot, "output.txt")) {
		t.Fatal("write root rejected")
	}
	if grant.AllowsWritePath(filepath.Join(readRoot, "input.txt")) {
		t.Fatal("read root was treated as a write root")
	}
}

func TestRunGrantDoesNotInventInputRoots(t *testing.T) {
	inputRoot := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{run.CandidateWorkspaceRoot()}, DisclosureRoots: []string{run.CandidateWorkspaceRoot()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if grant.AllowsReadPath(filepath.Join(inputRoot, "input.txt")) || grant.AllowsDisclosurePath(filepath.Join(inputRoot, "input.txt")) {
		t.Fatal("Run Grant invented an input root that the product entry did not supply")
	}
}

func TestGrantAuthorizesExactFileWithoutSibling(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "input.txt")
	sibling := filepath.Join(root, "sibling.txt")
	for _, path := range []string{input, sibling} {
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := newRun(t, "authority-1", t.TempDir())
	governor := authority.NewGovernor()
	scope := authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadFiles:       []string{input},
		DisclosureFiles: []string{input},
	}
	grant, err := governor.NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if scope.ReadFiles[0] != input || scope.DisclosureFiles[0] != input {
		t.Fatal("Run Grant changed caller input files")
	}
	scope.ReadFiles[0] = sibling
	scope.DisclosureFiles[0] = sibling
	if !grant.AllowsReadPath(input) || !grant.AllowsDisclosurePath(input) {
		t.Fatal("exact task input was not authorized")
	}
	if grant.AllowsReadPath(sibling) || grant.AllowsDisclosurePath(sibling) {
		t.Fatal("exact file Authority widened to a sibling")
	}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreGrant(data)
	if err != nil {
		t.Fatalf("RestoreGrant: %v", err)
	}
	if !restored.AllowsReadPath(input) || !restored.AllowsDisclosurePath(input) {
		t.Fatal("restored Authority lost the exact task input")
	}
	if restored.AllowsReadPath(sibling) || restored.AllowsDisclosurePath(sibling) {
		t.Fatal("restored exact file Authority widened to a sibling")
	}
}

func TestReadAndDisclosureFilesDoNotImplyOneAnother(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(input, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.WriteOrDelete},
		ReadFiles:    []string{input},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !grant.AllowsReadPath(input) || grant.AllowsDisclosurePath(input) {
		t.Fatal("local read implied model disclosure")
	}
}

func TestInteractionGrantUsesTheExistingGovernorWithoutRunAuthority(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(input, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	governor := authority.NewGovernor()
	grant, err := governor.NewInteractionGrant("authority-turn-1", "conversation-1", "turn-1", authority.Scope{
		Capabilities: []authority.Capability{
			authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete,
			authority.ExecuteLocalProcess, authority.SendToNetwork,
		},
		ReadFiles:       []string{input},
		DisclosureFiles: []string{input},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := authority.ValidateForTurn(grant, "conversation-1", "turn-1"); err != nil {
		t.Fatal(err)
	}
	if grant.RunID() != "" || grant.RunLineageID() != "" {
		t.Fatalf("interaction Grant has Run identity: %+v", grant)
	}
	if !grant.Allows(authority.ReadLocal) || !grant.Allows(authority.DiscloseToModel) || !grant.Allows(authority.SendToNetwork) {
		t.Fatalf("interaction Grant lost read capabilities: %v", grant.Capabilities())
	}
	for _, denied := range []authority.Capability{
		authority.WriteOrDelete, authority.ExecuteLocalProcess, authority.UseCredential, authority.ExternalEffect,
	} {
		if grant.Allows(denied) {
			t.Fatalf("interaction Grant retained %s", denied)
		}
	}
	if _, err := json.Marshal(grant); err == nil {
		t.Fatal("ephemeral interaction Grant was persisted")
	}
	if err := authority.ValidateForTurn(grant, "conversation-1", "turn-2"); err == nil {
		t.Fatal("interaction Grant was replayed into another turn")
	}
}

func TestGrantRejectsMixedRunAndInteractionSubjects(t *testing.T) {
	root := t.TempDir()
	_, err := authority.NewGovernor().NewGrant(authority.GrantSpec{
		ID: "authority-1", RunID: "run-1", RunLineageID: "lineage-1",
		ConversationID: "conversation-1", TurnID: "turn-1",
		Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{root},
	})
	if err == nil {
		t.Fatal("Grant accepted both Run and Interaction subjects")
	}
}

func TestValidateScopeForInputsRequiresOnlyLocalReadAuthority(t *testing.T) {
	input := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(input, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: input}})
	if err != nil {
		t.Fatal(err)
	}
	readOnly := authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadFiles: []string{input}}
	if err := authority.ValidateScopeForInputs(readOnly, inputs); err != nil {
		t.Fatalf("local-only task input rejected: %v", err)
	}
	complete := authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadFiles:       []string{input},
		DisclosureFiles: []string{input},
	}
	if err := authority.ValidateScopeForInputs(complete, inputs); err != nil {
		t.Fatalf("explicit task input Authority rejected: %v", err)
	}
}

func TestValidateScopeForInputSpecsRunsBeforeContentRegistration(t *testing.T) {
	allowedRoot := t.TempDir()
	allowed := filepath.Join(allowedRoot, "allowed.txt")
	if err := os.WriteFile(allowed, []byte("allowed"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	scope := authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal},
		ReadRoots:    []string{allowedRoot},
	}
	if err := authority.ValidateScopeForInputSpecs(scope, []work.InputSpec{{Path: allowed}}); err != nil {
		t.Fatalf("authorized input spec: %v", err)
	}
	if err := authority.ValidateScopeForInputSpecs(scope, []work.InputSpec{{Path: outside}}); err == nil {
		t.Fatal("input outside READ_LOCAL Authority was accepted before registration")
	}
}

func TestGrantIsAuthenticatedAndBoundToExactRunLineage(t *testing.T) {
	governor := authority.NewGovernor()
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := newRunGrant(t, governor, run, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreGrant(data)
	if err != nil {
		t.Fatalf("RestoreGrant: %v", err)
	}
	if err := authority.ValidateForRun(restored, run); err != nil {
		t.Fatalf("ValidateForRun: %v", err)
	}

	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	wire["run_id"] = "run-2"
	tampered, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.RestoreGrant(tampered); err == nil {
		t.Fatal("RestoreGrant accepted a tampered Run binding")
	}
	if _, err := authority.NewGovernor().RestoreGrant(data); err == nil {
		t.Fatal("a foreign Authority Governor restored the Grant")
	}

	other := newRun(t, "authority-1", run.CandidateWorkspaceRoot())
	if err := authority.ValidateForRun(restored, other); err == nil {
		t.Fatal("Grant was replayed into another Run lineage")
	}
}

func TestGrantAccessorsCannotMutateAuthority(t *testing.T) {
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := newRunGrant(t, authority.NewGovernor(), run, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	capabilities := grant.Capabilities()
	roots := grant.WriteRoots()
	capabilities[0] = authority.SendToNetwork
	roots[0] = t.TempDir()
	if grant.Allows(authority.SendToNetwork) {
		t.Fatal("capability accessor mutated Grant")
	}
	if !grant.AllowsWritePath(filepath.Join(run.CandidateWorkspaceRoot(), "result.txt")) {
		t.Fatal("root accessor mutated Grant")
	}
}

func TestCandidateExecutionGrantCannotWriteAuthenticatedBaseline(t *testing.T) {
	runRoot := t.TempDir()
	source := t.TempDir()
	run := newRun(t, "authority-1", runRoot)
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{
		Capabilities: []authority.Capability{authority.WriteOrDelete},
	})
	if err != nil {
		t.Fatal(err)
	}
	candidateWorkspace := filepath.Join(runRoot, "candidates", run.ID(), "attempt-0001", "workspace")
	baseline := filepath.Join(runRoot, "candidates", run.ID(), "baseline")
	if err := os.MkdirAll(candidateWorkspace, 0o700); err != nil {
		t.Fatal(err)
	}
	executionGrant, err := grant.ForCandidateExecution(source, candidateWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if !executionGrant.AllowsWritePath(filepath.Join(candidateWorkspace, "result.txt")) {
		t.Fatal("Execution Engine lost its candidate workspace")
	}
	if executionGrant.AllowsWritePath(filepath.Join(baseline, "sealed.txt")) {
		t.Fatalf("Execution Engine can mutate authenticated baseline through roots %v", executionGrant.WriteRoots())
	}
}

func newRunGrant(t *testing.T, governor *authority.Governor, run work.RunRecord, readRoot string) (authority.Grant, error) {
	t.Helper()
	return governor.NewRunGrant("authority-1", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{readRoot},
		DisclosureRoots: []string{readRoot},
	})
}

func newRun(t *testing.T, authorityID, candidateRoot string) work.RunRecord {
	t.Helper()
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-1", ContractRevision: contract, AuthorityGrantID: authorityID,
		CandidateWorkspaceRoot: candidateRoot, CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	return run
}
