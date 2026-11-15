package state_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
)

func TestCurrentWorkReadersStillAuthenticateOldRunVersions(t *testing.T) {
	for _, fault := range []string{"tampered_old", "missing_first"} {
		t.Run(fault, func(t *testing.T) {
			wg, ag, contract, run, attempt, grant := newRecords(t, "run-current")
			root := t.TempDir()
			s := state.NewStore(root)
			if err := s.SaveInitialWork(context.Background(), contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			for _, request := range []string{"resume-a", "resume-b", "resume-c"} {
				run, attempt = resumeCorrelatedWork(t, s, wg, run, attempt, request)
			}
			og := outcome.NewGovernor()
			evidence, err := og.RecordExecutionFact("evidence-current", contract, run, attempt, execution.NewWorkerMessageFact("observed output"))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SaveEvidence(context.Background(), contract, run, attempt, evidence); err != nil {
				t.Fatal(err)
			}
			readers := map[string]func() error{
				"run_outcome": func() error {
					d, a, records, err := s.LoadRunOutcome(og, wg, run)
					if err == nil && (d != nil || a != nil || len(records) != 1 || records[0].ID() != evidence.ID()) {
						t.Fatal("combined lookup changed unassessed work")
					}
					return err
				},
				"run_with_contract": func() error {
					got, task, err := s.LoadRunWithContract(wg, run.ID())
					if err == nil && (got.Version() != run.Version() || task.Identity() != run.ContractIdentity()) {
						t.Fatal("lost current Run or its authenticated contract")
					}
					return err
				},
				"authority": func() error {
					got, err := s.LoadAuthority(ag, wg, run.ID())
					if err == nil && got.ID() != grant.ID() {
						t.Fatal("lost current authority")
					}
					return err
				},
				"contract": func() error {
					got, err := s.LoadCurrentTaskContract(wg, run.ID())
					if err == nil && got.ID() != contract.ID() {
						t.Fatal("lost current contract")
					}
					return err
				},
				"attempt_evidence": func() error {
					got, err := s.LoadAttemptEvidence(og, wg, run.ID(), attempt.Sequence())
					if err == nil && (len(got) != 1 || got[0].ID() != evidence.ID()) {
						t.Fatal("lost current evidence")
					}
					return err
				},
				"evidence": func() error {
					got, err := s.LoadEvidence(og, wg, run.ID(), evidence.ID())
					if err == nil && got.ID() != evidence.ID() {
						t.Fatal("lost evidence")
					}
					return err
				},
			}
			for name, read := range readers {
				if err := read(); err != nil {
					t.Fatalf("%s rejected valid current work: %v", name, err)
				}
			}
			dir := filepath.Join(root, "runs", run.ID())
			if fault == "missing_first" {
				err = os.Remove(filepath.Join(dir, "run-v00000000000000000001.json"))
			} else {
				path := filepath.Join(dir, "run-v00000000000000000002.json")
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					t.Fatal(readErr)
				}
				changed := strings.ReplaceAll(string(data), "retry", "untrusted")
				if changed == string(data) {
					t.Fatal("fixture did not change")
				}
				err = os.WriteFile(path, []byte(changed), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			// Reuse the reader: current-only queries must not become a stale cache.
			for name, read := range readers {
				if err := read(); err == nil {
					t.Errorf("%s ignored %s in historical Run", name, fault)
				}
			}
		})
	}
}
