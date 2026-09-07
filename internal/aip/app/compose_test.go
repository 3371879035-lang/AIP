package app

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestOptionsAcceptCapabilitiesNotWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(Options{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("Options still accepts a whole Runtime")
	}
	for _, name := range []string{"InteractionProvider", "ExecutionProvider"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("Options is missing %s", name)
		}
	}
}

func TestComposeSuppliesProductionClockAndIDs(t *testing.T) {
	host, err := Compose(context.Background(), Options{
		InteractionProvider: testutil.NewMock("interaction"),
		ExecutionProvider:   testutil.NewMock("execution"),
		StateRoot:           t.TempDir(),
		CandidateRoot:       t.TempDir(),
	})
	if err != nil || host == nil {
		t.Fatalf("Compose = %v, %v", host, err)
	}
}

func TestRandomIDsAreKindedAndDistinct(t *testing.T) {
	ids := randomIDs{}
	first, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != len("turn-")+32 || first[:5] != "turn-" {
		t.Fatalf("unexpected IDs %q %q", first, second)
	}
}

func TestComposeCrashWindowRecoversCommittedRequestWithoutCallingModelOrCreatingRun(t *testing.T) {
	ctx := context.Background()
	stateRoot := t.TempDir()
	candidateRoot := t.TempDir()
	source := t.TempDir()
	store := state.NewStore(stateRoot)
	workOwner, err := store.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityOwner, err := store.LoadOrCreateOwner(ctx, state.AuthorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	workGovernor, err := work.NewGovernorWithOwner(workOwner)
	if err != nil {
		t.Fatal(err)
	}
	authorityGovernor, err := authority.NewGovernorWithOwner(authorityOwner)
	if err != nil {
		t.Fatal(err)
	}
	createdAt := time.Unix(100, 0).UTC()
	contract, err := workGovernor.NewTaskContractRevision("run-original", 1, work.ContractDraft{
		Goal: "create a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := workGovernor.NewRun(work.NewRunParams{
		ID: "run-original", ConversationID: "conversation-1", RequestID: "request-1", TurnID: "turn-original",
		ContractRevision: contract, AuthorityGrantID: "authority-original",
		CandidateWorkspaceRoot: filepath.Join(candidateRoot, "run-original"), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := workGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.Protected}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := authorityGovernor.NewRunGrant("authority-original", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}

	interactionModel := testutil.NewMock("interaction-must-not-run")
	executionModel := testutil.NewMock("execution-must-not-run")
	turnHost, err := Compose(ctx, Options{
		InteractionProvider: interactionModel, ExecutionProvider: executionModel,
		StateRoot: stateRoot, CandidateRoot: candidateRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{
		ConversationID: "conversation-1", RequestID: "request-1", UserInput: "Create a report.",
		Workspace: source, Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RunID != "run-original" || receipt.TurnID != "turn-original" || interactionModel.CallCount() != 0 || executionModel.CallCount() != 0 {
		t.Fatalf("recovered receipt = %+v; calls interaction=%d execution=%d", receipt, interactionModel.CallCount(), executionModel.CallCount())
	}
	ids, err := store.ListRunIDs(ctx)
	if err != nil || !reflect.DeepEqual(ids, []string{"run-original"}) {
		t.Fatalf("Run IDs = %v, %v", ids, err)
	}
}
