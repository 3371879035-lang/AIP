package state_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestTaskRevisionResumptionCommitWindows(t *testing.T) {
	for _, window := range []string{"before-attempt", "after-attempt", "after-contract"} {
		t.Run(window, func(t *testing.T) {
			ctx := context.Background()
			wg, _, contract, run, attempt, grant := newRecords(t, "revision-run")
			root := t.TempDir()
			store := state.NewStore(root)
			if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			failed, err := wg.FailAttempt(run, attempt, "network unavailable", time.Unix(101, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			blocked, err := wg.BlockRun(run, "network unavailable", time.Unix(101, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
				t.Fatal(err)
			}
			draft := work.ContractDraft{Goal: "produce a revised report", ObservableResults: []string{"revised findings"}}
			nextContract, resumed, nextAttempt, err := wg.ReviseRunForRequest(blocked, contract, draft, "revise", "sha256:"+strings.Repeat("a", 64), "revision-turn", time.Unix(102, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			write := func(name string, record any) {
				t.Helper()
				data, err := json.MarshalIndent(record, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), name), append(data, '\n'), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if window != "before-attempt" {
				write("attempt-0002-v00000000000000000001.json", nextAttempt)
			}
			if window == "after-contract" {
				write(nextContract.ID()+".json", nextContract)
			}
			store = state.NewStore(root)
			current, currentContract, err := store.LoadRunWithContract(wg, run.ID())
			if err != nil || current.Status() != work.RunBlocked || currentContract.Identity() != contract.Identity() {
				t.Fatalf("uncommitted revision became visible: %v", err)
			}
			pending, found, err := store.PendingResumptionAttempt(wg, blocked)
			if err != nil || found != (window != "before-attempt") {
				t.Fatalf("pending=%v err=%v", found, err)
			}
			if found {
				nextContract, resumed, nextAttempt, err = wg.ReviseRunForRequest(blocked, contract, draft, pending.RequestID(), pending.RequestHash(), pending.TurnID(), pending.StartedAt())
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := store.SaveResumption(ctx, blocked, resumed, nextAttempt); err == nil {
				t.Fatal("revision committed without its contracts")
			}
			if err := store.SaveResumption(ctx, blocked, resumed, nextAttempt, contract, nextContract); err != nil {
				t.Fatal(err)
			}
			current, currentContract, err = store.LoadRunWithContract(wg, run.ID())
			if err != nil || current.ContractRevisionID() != nextContract.ID() || currentContract.Identity() != nextContract.Identity() || current.AuthorityGrantID() != grant.ID() {
				t.Fatalf("committed revision: %v", err)
			}
			if _, _, _, err := wg.ReviseRunForRequest(current, contract, draft, "stale", "sha256:"+strings.Repeat("b", 64), "stale-turn", time.Unix(103, 0).UTC()); err == nil {
				t.Fatal("stale goal accepted")
			}
			failed, err = wg.FailAttempt(current, nextAttempt, "interrupted", time.Unix(103, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			blocked, err = wg.BlockRun(current, "interrupted", time.Unix(103, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveFailureAndBlock(ctx, current, nextAttempt, failed, blocked); err != nil {
				t.Fatal(err)
			}
			third, run3, attempt3, err := wg.ReviseRunForRequest(blocked, nextContract, work.ContractDraft{Goal: "A third agreed outcome", ObservableResults: []string{"A third result"}}, "revise-again", "sha256:"+strings.Repeat("c", 64), "third-turn", time.Unix(104, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveResumption(ctx, blocked, run3, attempt3, nextContract, third); err != nil {
				t.Fatal(err)
			}
			if latest, err := store.LoadCurrentTaskContract(wg, run.ID()); err != nil || latest.Revision() != 3 {
				t.Fatalf("second revision failed: %v", err)
			}
			// Even latest-only readers must authenticate intermediate contract transitions.
			name := filepath.Join(root, "runs", run.ID(), nextContract.ID()+".json")
			if err := os.WriteFile(name, []byte(`{}`), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := store.LoadCurrentTaskContract(wg, run.ID()); err == nil {
				t.Fatal("corrupt revision accepted")
			}
		})
	}
}
