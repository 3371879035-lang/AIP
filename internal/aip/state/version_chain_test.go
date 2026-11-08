package state_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

// These cases protect against skipping authentication, filename identity, or
// predecessor checks when the two history readers share their traversal.
func TestWorkVersionReadersPreserveAuthenticatedChains(t *testing.T) {
	for _, kind := range []string{"Run", "Attempt"} {
		for _, fault := range []string{"none", "tampered", "wrong_version", "missing_first", "forked_predecessor"} {
			t.Run(kind+"/"+fault, func(t *testing.T) {
				wg, _, contract, run, attempt, grant := newRecords(t, "run-chain")
				root := t.TempDir()
				store := state.NewStore(root)
				ctx := context.Background()
				if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
					t.Fatal(err)
				}
				finished := attempt.StartedAt().Add(time.Second)
				failed, err := wg.FailAttempt(run, attempt, "implementation failed", finished)
				if err != nil {
					t.Fatal(err)
				}
				blocked, err := wg.BlockRun(run, "implementation failed", finished)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SaveFailureAndBlock(ctx, run, attempt, failed, blocked); err != nil {
					t.Fatal(err)
				}
				prefix := "run-v"
				if kind == "Attempt" {
					prefix = "attempt-0001-v"
				}
				path := func(version int) string {
					return filepath.Join(root, "runs", run.ID(), fmt.Sprintf("%s%020d.json", prefix, version))
				}
				write := func(version int, record any) {
					t.Helper()
					data, err := json.Marshal(record)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path(version), data, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var initial any = run
				if kind == "Attempt" {
					initial = attempt
				}
				switch fault {
				case "tampered":
					data, err := os.ReadFile(path(2))
					if err != nil {
						t.Fatal(err)
					}
					data = []byte(strings.ReplaceAll(string(data), "implementation failed", "untrusted explanation"))
					if err := os.WriteFile(path(2), data, 0o600); err != nil {
						t.Fatal(err)
					}
				case "wrong_version":
					write(2, initial)
				case "missing_first":
					if err := os.Remove(path(1)); err != nil {
						t.Fatal(err)
					}
				case "forked_predecessor":
					other, err := wg.NewRun(work.NewRunParams{ID: run.ID(), ContractRevision: contract,
						AuthorityGrantID: grant.ID(), CandidateWorkspaceRoot: run.CandidateWorkspaceRoot(), CreatedAt: run.CreatedAt()})
					if err != nil {
						t.Fatal(err)
					}
					if kind == "Run" {
						write(1, other)
					} else {
						otherAttempt, err := wg.NewAttempt(other, 1, attempt.StartedAt())
						if err != nil {
							t.Fatal(err)
						}
						write(1, otherAttempt)
					}
				}
				// Reopen from disk rather than relying on the original typed records.
				reader := state.NewStore(root)
				if kind == "Run" {
					var got work.RunRecord
					got, err = reader.LoadRun(wg, run.ID())
					if fault == "none" && (got.Version() != 2 || got.Status() != work.RunBlocked || got.BlockReason() != "implementation failed") {
						t.Fatalf("wrong recovered Run: %+v", got)
					}
				} else {
					var got work.AttemptRecord
					got, err = reader.LoadAttempt(wg, run.ID(), 1)
					if fault == "none" && (got.Version() != 2 || got.Status() != work.AttemptFailed || got.Failure() != "implementation failed") {
						t.Fatalf("wrong recovered Attempt: %+v", got)
					}
				}
				if (err != nil) != (fault != "none") {
					t.Fatalf("history accepted/rejected incorrectly: %v", err)
				}
				if fault == "forked_predecessor" && !strings.Contains(err.Error(), "validate "+kind+" version chain") {
					t.Fatalf("predecessor check was bypassed: %v", err)
				}
				if fault == "wrong_version" && !strings.Contains(err.Error(), kind+" path does not match record identity") {
					t.Fatalf("filename identity check was bypassed: %v", err)
				}
			})
		}
	}
}
