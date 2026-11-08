package state_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestStorePersistsOnlyTypedOwnerRecordsAtStablePaths(t *testing.T) {
	root := t.TempDir()
	governor, authorityGovernor, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(root)
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatalf("SaveInitialWork: %v", err)
	}
	for _, name := range []string{"task-contract-0001.json", "authority.json", "attempt-0001-v00000000000000000001.json", "run-v00000000000000000001.json"} {
		if _, err := os.Stat(filepath.Join(root, "runs", "run-1", name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
	loadedContract, err := store.LoadTaskContract(governor, "run-1", 1)
	if err != nil || loadedContract.Draft().Goal != "produce a report" {
		t.Fatalf("LoadTaskContract = %#v, %v", loadedContract, err)
	}
	loadedAttempt, err := store.LoadAttempt(governor, "run-1", 1)
	if err != nil || loadedAttempt.Status() != work.AttemptRunning {
		t.Fatalf("LoadAttempt = %#v, %v", loadedAttempt, err)
	}
	loadedRun, err := store.LoadRun(governor, "run-1")
	if err != nil || loadedRun.Status() != work.RunRunning || loadedRun.Version() != 1 {
		t.Fatalf("LoadRun = %#v, %v", loadedRun, err)
	}
	loadedGrant, err := store.LoadAuthority(authorityGovernor, governor, "run-1")
	if err != nil || loadedGrant.ID() != "authority-0001" || loadedGrant.RunLineageID() != run.LineageID() {
		t.Fatalf("LoadAuthority = %#v, %v", loadedGrant, err)
	}
}

func TestImmutableRecordsCannotBeOverwritten(t *testing.T) {
	_, _, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err == nil {
		t.Fatal("initial work overwrite succeeded")
	}
}

func TestFindRunRequestUsesAuthenticatedWorkCorrelation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	governor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision("run-correlated", 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-correlated", ConversationID: "conversation-1", RequestID: "request-1", TurnID: "turn-1",
		ContractRevision: contract, AuthorityGrantID: "authority-0001",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := newRunGrant(t, authorityGovernor, run, run.CandidateWorkspaceRoot())
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}

	got, found, err := store.FindRunRequest(ctx, governor, "conversation-1", "request-1")
	if err != nil || !found || got.Run.ID() != run.ID() || got.Continuation || got.TurnID != "turn-1" || got.Hash != "" {
		t.Fatalf("FindRunRequest = %+v, %v, %v", got, found, err)
	}
	if _, found, err := store.FindRunRequest(ctx, governor, "conversation-2", "request-1"); err != nil || found {
		t.Fatalf("cross-conversation lookup = found %v, err %v", found, err)
	}
}

func TestLoadAuthorityRejectsTampering(t *testing.T) {
	root := t.TempDir()
	workGovernor, authorityGovernor, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(root)
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "runs", "run-1", "authority.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "READ_LOCAL", "SEND_TO_NETWORK", 1))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadAuthority(authorityGovernor, workGovernor, "run-1"); err == nil {
		t.Fatal("LoadAuthority accepted a modified capability")
	}
}

func TestInitialPersistenceRejectsAuthorityFromAnotherRunLineage(t *testing.T) {
	_, _, contract, run, attempt, _ := newRecords(t, "run-1")
	_, _, _, _, _, foreignGrant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, foreignGrant); err == nil {
		t.Fatal("initial work accepted an Authority Grant from another Run lineage")
	}
}

func TestRunPersistenceRejectsStaleAndSkippedVersionsAcrossStores(t *testing.T) {
	root := t.TempDir()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	first := state.NewStore(root)
	second := state.NewStore(root)
	if err := first.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "waiting for user", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SaveRun(context.Background(), run, blocked); err != nil {
		t.Fatalf("SaveRun version 2: %v", err)
	}
	if err := second.SaveRun(context.Background(), run, blocked); err == nil {
		t.Fatal("stale run update succeeded through a second Store")
	}
}

func TestAttemptTransitionRequiresLatestRunningRun(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(run, attempt, "worker failed", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "waiting for user", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRun(ctx, run, blocked); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(ctx, run, attempt, failed); err == nil {
		t.Fatal("stale running Run allowed an Attempt transition after Run was blocked")
	}
	loaded, err := store.LoadAttempt(governor, "run-1", 1)
	if err != nil || loaded.Status() != work.AttemptRunning {
		t.Fatalf("stale transition changed Attempt: %s, %v", loaded.Status(), err)
	}
}

func TestStorePublishesFailureBlockAndSameRunResumption(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(run, attempt, "provider unavailable", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "provider unavailable", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
		t.Fatalf("SaveFailureAndBlock: %v", err)
	}
	loadedRun, err := store.LoadRun(governor, run.ID())
	if err != nil || loadedRun.Status() != work.RunBlocked {
		t.Fatalf("blocked Run = %+v, %v", loadedRun, err)
	}
	loadedAttempt, err := store.LoadAttempt(governor, run.ID(), 1)
	if err != nil || loadedAttempt.Status() != work.AttemptFailed {
		t.Fatalf("failed Attempt = %+v, %v", loadedAttempt, err)
	}

	resumed, next, err := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveResumption(ctx, blocked, resumed, next); err != nil {
		t.Fatalf("SaveResumption: %v", err)
	}
	loadedRun, err = store.LoadRun(governor, run.ID())
	if err != nil || loadedRun.Status() != work.RunRunning || loadedRun.LineageID() != run.LineageID() {
		t.Fatalf("resumed Run = %+v, %v", loadedRun, err)
	}
	loadedAttempt, err = store.LoadAttempt(governor, run.ID(), 2)
	if err != nil || loadedAttempt.Status() != work.AttemptRunning || loadedAttempt.ID() != "attempt-0002" {
		t.Fatalf("resumed Attempt = %+v, %v", loadedAttempt, err)
	}
	if _, err := store.LoadAttempt(governor, run.ID(), 3); err == nil {
		t.Fatal("loaded an Attempt sequence not linked by the authoritative Run")
	}
}

func TestStorePublishesInterruptionAndBlockAtomically(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	interrupted, err := governor.InterruptAttempt(run, attempt, "process stopped", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "execution was interrupted", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInterruptionAndBlock(ctx, run, attempt, interrupted, blocked); err != nil {
		t.Fatalf("SaveInterruptionAndBlock: %v", err)
	}
	loadedRun, err := store.LoadRun(governor, run.ID())
	if err != nil || loadedRun.Status() != work.RunBlocked {
		t.Fatalf("blocked Run = %+v, %v", loadedRun, err)
	}
	loadedAttempt, err := store.LoadAttempt(governor, run.ID(), 1)
	if err != nil || loadedAttempt.Status() != work.AttemptInterrupted || loadedAttempt.Interruption() == "" {
		t.Fatalf("interrupted Attempt = %+v, %v", loadedAttempt, err)
	}
}

func TestUncommittedFailedAttemptDoesNotOverrideRunningRun(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(run, attempt, "worker failed", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(failed, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join(root, "runs", run.ID(), "attempt-0001-v00000000000000000002.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.LoadAttempt(governor, run.ID(), 1)
	if err != nil || loaded.Status() != work.AttemptRunning {
		t.Fatalf("authoritative Attempt = %+v, %v", loaded, err)
	}
	pending, found, err := store.PendingAttemptClosure(governor, run)
	if err != nil || !found || pending.Status() != work.AttemptFailed {
		t.Fatalf("pending closure = %+v, found=%v, err=%v", pending, found, err)
	}
}

func TestExecutionResumptionCommitRestoresSameAttemptAfterCrash(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-resume")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	interrupted, err := governor.InterruptAttempt(run, attempt, "connection interrupted", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(run, "connection interrupted", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveInterruptionAndBlock(ctx, run, attempt, interrupted, blocked); err != nil {
		t.Fatal(err)
	}
	hash := "sha256:" + strings.Repeat("a", 64)
	_, staged, err := governor.ResumeExecutionForRequest(blocked, interrupted, "resume", hash, "turn-resume", time.Unix(102, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(staged, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), "attempt-0001-v00000000000000000003.json"), append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	visible, err := store.LoadAttempt(governor, run.ID(), 1)
	if err != nil || visible.Status() != work.AttemptInterrupted || visible.Version() != 2 {
		t.Fatalf("uncommitted execution resumed itself: %+v %v", visible, err)
	}
	pending, found, err := store.PendingResumptionAttempt(governor, blocked)
	if err != nil || !found || pending.ID() != attempt.ID() || pending.RequestHash() != hash {
		t.Fatalf("pending same-Attempt resumption = %+v %v %v", pending, found, err)
	}
	resumed, recreated, err := governor.ResumeExecutionForRequest(blocked, interrupted, "resume", hash, "turn-resume", time.Unix(103, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveExecutionResumption(ctx, blocked, resumed, interrupted, recreated); err != nil {
		t.Fatal(err)
	}
	visible, err = store.LoadAttempt(governor, run.ID(), 1)
	if err != nil || visible.Status() != work.AttemptRunning || !visible.StartedAt().Equal(attempt.StartedAt()) {
		t.Fatalf("same-Attempt resumption lost identity: %+v %v", visible, err)
	}
	if err := store.SaveExecutionResumption(ctx, blocked, resumed, interrupted, recreated); err == nil {
		t.Fatal("stale blocked Run resumed twice")
	}
}

func TestPendingResumptionAttemptRecreatesInterruptedSuccessor(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, _ := governor.FailAttempt(run, attempt, "worker failed", time.Unix(101, 0).UTC())
	blocked, _ := governor.BlockRun(run, "worker failed", time.Unix(101, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
		t.Fatal(err)
	}
	startedAt := time.Unix(102, 0).UTC()
	_, next, err := governor.ResumeRun(blocked, startedAt)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join(root, "runs", run.ID(), "attempt-0002-v00000000000000000001.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, found, err := store.PendingResumptionAttempt(governor, blocked)
	if err != nil || !found || !got.StartedAt().Equal(startedAt) || got.ID() != next.ID() || got.RunID() != run.ID() {
		t.Fatalf("pending resumption attempt = %+v, found=%v, err=%v", got, found, err)
	}
	resumed, recreated, err := governor.ResumeRun(blocked, got.StartedAt())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveResumption(ctx, blocked, resumed, recreated); err != nil {
		t.Fatalf("finish interrupted resumption: %v", err)
	}
}

func TestStoreListsAuthoritativeRunDirectoriesDeterministically(t *testing.T) {
	ctx := context.Background()
	store := state.NewStore(t.TempDir())
	for _, runID := range []string{"run-b", "run-a"} {
		_, _, contract, run, attempt, grant := newRecords(t, runID)
		if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := store.ListRunIDs(ctx)
	if err != nil {
		t.Fatalf("ListRunIDs: %v", err)
	}
	if !reflect.DeepEqual(ids, []string{"run-a", "run-b"}) {
		t.Fatalf("Run IDs = %v", ids)
	}
}

func TestStoreRejectsStaleResumptionAcrossStores(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	first := state.NewStore(root)
	second := state.NewStore(root)
	if err := first.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, _ := governor.FailAttempt(run, attempt, "provider unavailable", time.Unix(101, 0).UTC())
	blocked, _ := governor.BlockRun(run, "provider unavailable", time.Unix(101, 0).UTC())
	if err := first.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
		t.Fatal(err)
	}
	resumed, next, _ := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	if err := first.SaveResumption(ctx, blocked, resumed, next); err != nil {
		t.Fatal(err)
	}
	if err := second.SaveResumption(ctx, blocked, resumed, next); err == nil {
		t.Fatal("stale Store replayed an already committed resumption")
	}
}

func TestStoreResumptionRecoversMatchingInterruptedAttemptWrite(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, _ := governor.FailAttempt(run, attempt, "provider unavailable", time.Unix(101, 0).UTC())
	blocked, _ := governor.BlockRun(run, "provider unavailable", time.Unix(101, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
		t.Fatal(err)
	}
	resumed, next, _ := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	orphan := filepath.Join(root, "runs", run.ID(), "attempt-0002-v00000000000000000001.json")
	if err := os.WriteFile(orphan, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveResumption(ctx, blocked, resumed, next); err != nil {
		t.Fatalf("matching interrupted write was not recovered: %v", err)
	}
	loaded, err := store.LoadRun(governor, run.ID())
	if err != nil || loaded.Status() != work.RunRunning {
		t.Fatalf("resumed Run = %+v, %v", loaded, err)
	}
}

func TestStoreResumptionRejectsDifferentInterruptedAttemptWrite(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	failed, _ := governor.FailAttempt(run, attempt, "provider unavailable", time.Unix(101, 0).UTC())
	blocked, _ := governor.BlockRun(run, "provider unavailable", time.Unix(101, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
		t.Fatal(err)
	}
	resumed, next, _ := governor.ResumeRun(blocked, time.Unix(102, 0).UTC())
	orphan := filepath.Join(root, "runs", run.ID(), "attempt-0002-v00000000000000000001.json")
	if err := os.WriteFile(orphan, []byte(`{"forged":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveResumption(ctx, blocked, resumed, next); err == nil {
		t.Fatal("different interrupted Attempt was accepted")
	}
	loaded, err := store.LoadRun(governor, run.ID())
	if err != nil || loaded.Status() != work.RunBlocked {
		t.Fatalf("failed resumption changed authoritative Run: %+v, %v", loaded, err)
	}
}

func TestLoadsRejectAuthenticatedRecordReplayUnderHigherVersionName(t *testing.T) {
	governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	runDir := filepath.Join(root, "runs", "run-1")
	for source, replay := range map[string]string{
		"run-v00000000000000000001.json":          "run-v00000000000000000999.json",
		"attempt-0001-v00000000000000000001.json": "attempt-0001-v00000000000000000999.json",
	} {
		data, err := os.ReadFile(filepath.Join(runDir, source))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runDir, replay), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.LoadRun(governor, "run-1"); err == nil {
		t.Fatal("Run loader accepted an authenticated old record under a higher version filename")
	}
	if _, err := store.LoadAttempt(governor, "run-1", 1); err == nil {
		t.Fatal("Attempt loader accepted an authenticated old record under a higher version filename")
	}
}

func TestLoadsRejectUntrustedSparseVersionWithoutScalingWork(t *testing.T) {
	for _, recordName := range []string{
		"run-v18446744073709551615.json",
		"attempt-0001-v18446744073709551615.json",
	} {
		t.Run(recordName, func(t *testing.T) {
			governor, _, contract, run, attempt, grant := newRecords(t, "run-1")
			root := t.TempDir()
			store := state.NewStore(root)
			if err := store.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "runs", "run-1", recordName), []byte("not authenticated"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.LoadRun(governor, "run-1"); err == nil {
				t.Fatal("loader accepted a sparse version selected by an untrusted filename")
			}
		})
	}
}

func TestLoadsRejectSameGovernorRecordsFromAnotherRunLineage(t *testing.T) {
	ctx := context.Background()
	governor := work.NewGovernor()
	authorityGovernor := authority.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	newLineage := func(root, goal string) (work.TaskContractRevision, work.RunRecord, work.AttemptRecord, authority.Grant) {
		contract, err := governor.NewTaskContractRevision("run-1", 1, work.ContractDraft{
			Goal: goal, ObservableResults: []string{"the result exists"},
		}, createdAt)
		if err != nil {
			t.Fatal(err)
		}
		run, err := governor.NewRun(work.NewRunParams{
			ID: "run-1", ContractRevision: contract, AuthorityGrantID: "authority-0001",
			CandidateWorkspaceRoot: root, CreatedAt: createdAt,
		})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := governor.NewAttempt(run, 1, createdAt)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := newRunGrant(t, authorityGovernor, run, root)
		if err != nil {
			t.Fatal(err)
		}
		return contract, run, attempt, grant
	}

	candidateRoot := t.TempDir()
	firstRoot := t.TempDir()
	firstStore := state.NewStore(firstRoot)
	firstContract, firstRun, firstAttempt, firstGrant := newLineage(candidateRoot, "produce a report")
	if err := firstStore.SaveInitialWork(ctx, firstContract, firstRun, firstAttempt, firstGrant); err != nil {
		t.Fatal(err)
	}

	secondRoot := t.TempDir()
	secondStore := state.NewStore(secondRoot)
	secondContract, secondRun, secondAttempt, secondGrant := newLineage(candidateRoot, "delete the project")
	if err := secondStore.SaveInitialWork(ctx, secondContract, secondRun, secondAttempt, secondGrant); err != nil {
		t.Fatal(err)
	}
	failed, err := governor.FailAttempt(secondRun, secondAttempt, "alternate branch", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := secondStore.SaveAttempt(ctx, secondRun, secondAttempt, failed); err != nil {
		t.Fatal(err)
	}
	blocked, err := governor.BlockRun(secondRun, "alternate branch", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := secondStore.SaveRun(ctx, secondRun, blocked); err != nil {
		t.Fatal(err)
	}

	firstDir := filepath.Join(firstRoot, "runs", "run-1")
	secondDir := filepath.Join(secondRoot, "runs", "run-1")
	for _, name := range []string{
		"run-v00000000000000000002.json",
		"attempt-0001-v00000000000000000002.json",
	} {
		data, err := os.ReadFile(filepath.Join(secondDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(firstDir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := firstStore.LoadRun(governor, "run-1"); err == nil {
		t.Fatal("Run loader accepted a same-Governor record from another lineage")
	}
	if _, err := firstStore.LoadAttempt(governor, "run-1", 1); err == nil {
		t.Fatal("Attempt loader accepted a same-Governor record from another lineage")
	}
}

func TestStoreRejectsForeignGovernorSuccessors(t *testing.T) {
	ctx := context.Background()
	store := state.NewStore(t.TempDir())
	owner, _, contract, run, attempt, grant := newRecords(t, "run-1")
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	foreign, _, _, foreignRun, foreignAttempt, _ := newRecords(t, "run-1")
	foreignBlocked, err := foreign.BlockRun(foreignRun, "forged block", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRun(ctx, run, foreignBlocked); err == nil {
		t.Fatal("foreign Governor replaced the persisted Run owner")
	}
	foreignFailed, err := foreign.FailAttempt(foreignRun, foreignAttempt, "forged failure", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAttempt(ctx, run, attempt, foreignFailed); err == nil {
		t.Fatal("foreign Governor replaced the persisted Attempt owner")
	}
	loaded, err := store.LoadRun(owner, "run-1")
	if err != nil || loaded.Status() != work.RunRunning {
		t.Fatalf("owner Run changed after foreign update: %s, %v", loaded.Status(), err)
	}
}

func TestInitialPersistenceRejectsMixedGovernors(t *testing.T) {
	ctx := context.Background()
	owner, _, contract, run, _, grant := newRecords(t, "run-1")
	_, _, _, _, foreignAttempt, _ := newRecords(t, "run-1")
	store := state.NewStore(t.TempDir())
	if err := store.SaveInitialWork(ctx, contract, run, foreignAttempt, grant); err == nil {
		t.Fatal("initial work accepted an Attempt from another Governor")
	}
	if _, err := store.LoadRun(owner, "run-1"); err == nil {
		t.Fatal("rejected mixed initial work still published an authoritative Run")
	}
}

func TestStoreRejectsLinkedRunDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "runs", "run-1")); err != nil {
		t.Skipf("symbolic links are unavailable on this host: %v", err)
	}
	_, _, contract, run, attempt, grant := newRecords(t, "run-1")
	if err := state.NewStore(root).SaveInitialWork(context.Background(), contract, run, attempt, grant); err == nil {
		t.Fatal("Store followed a linked Run directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Store wrote outside its state root: %v", entries)
	}
}

func TestStoreHasNoGenericPersistenceBackdoor(t *testing.T) {
	typeOfStore := reflect.TypeOf((*state.Store)(nil))
	for index := 0; index < typeOfStore.NumMethod(); index++ {
		method := typeOfStore.Method(index)
		for parameter := 1; parameter < method.Type.NumIn(); parameter++ {
			if method.Type.In(parameter).Kind() == reflect.Interface && method.Type.In(parameter).NumMethod() == 0 {
				t.Fatalf("Store.%s accepts generic interface parameter %s", method.Name, method.Type.In(parameter))
			}
		}
	}
}

func newRecords(t testing.TB, runID string) (*work.Governor, *authority.Governor, work.TaskContractRevision, work.RunRecord, work.AttemptRecord, authority.Grant) {
	t.Helper()
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision(runID, 1, work.ContractDraft{
		Goal: "produce a report", ObservableResults: []string{"the report exists"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: "authority-0001",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	authorityGovernor := authority.NewGovernor()
	grant, err := newRunGrant(t, authorityGovernor, run, run.CandidateWorkspaceRoot())
	if err != nil {
		t.Fatal(err)
	}
	return governor, authorityGovernor, contract, run, attempt, grant
}

func newRunGrant(t testing.TB, governor *authority.Governor, run work.RunRecord, readRoot string) (authority.Grant, error) {
	t.Helper()
	return governor.NewRunGrant("authority-0001", run, authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:       []string{readRoot},
		DisclosureRoots: []string{readRoot},
	})
}
