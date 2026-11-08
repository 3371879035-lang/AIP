package state_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

func TestStorePersistsIndependentOutcomeRecords(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%t", interrupted), func(t *testing.T) {
			ctx := context.Background()
			workGovernor, _, contract, run, attempt, grant := newRecords(t, "run-1")
			stateRoot := t.TempDir()
			store := state.NewStore(stateRoot)
			if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
				t.Fatal(err)
			}
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "input.txt"), []byte("source"), 0o600); err != nil {
				t.Fatal(err)
			}
			candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "result.txt"), []byte("result"), 0o600); err != nil {
				t.Fatal(err)
			}
			finished, err := workGovernor.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveAttempt(ctx, run, attempt, finished); err != nil {
				t.Fatal(err)
			}
			history, err := store.LoadAttempts(workGovernor, run.ID(), 1, 1)
			if err != nil || len(history) != 1 || history[0].Status() != work.AttemptSucceeded || history[0].CandidateHash() != finished.CandidateHash() {
				t.Fatalf("succeeded Attempt must remain visible before verification: %v, %v", history, err)
			}

			outcomeGovernor := outcome.NewGovernor()
			finding, err := outcomeGovernor.RecordHarnessFinding("evidence-1", contract, run, finished, outcome.Finding{
				ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveEvidence(ctx, contract, run, finished, finding); err != nil {
				t.Fatal(err)
			}
			acceptance, err := outcomeGovernor.Evaluate("acceptance-1", contract, run, finished, []outcome.EvidenceRecord{finding})
			if err != nil {
				t.Fatal(err)
			}
			completed, err := workGovernor.CompleteRun(run, acceptance.ID(), time.Unix(102, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			delivery, err := outcomeGovernor.OfferCandidate("delivery-1", completed, finished, candidate, acceptance, nil)
			if err != nil {
				t.Fatal(err)
			}
			completed, err = workGovernor.AttachOutcome(completed, acceptance.ID(), delivery.ID())
			if err != nil {
				t.Fatal(err)
			}
			publish := func(ctx context.Context, assessed outcome.AcceptanceRecord, records []outcome.EvidenceRecord, offered outcome.DeliveryRecord) error {
				return store.PublishRunOutcome(ctx, contract, run, completed, finished, assessed, records, offered)
			}
			for _, fault := range []string{"cancelled", "invalid_acceptance", "missing_evidence_batch", "missing_evidence_file", "changed_evidence_file", "invalid_delivery"} {
				t.Run(fault, func(t *testing.T) {
					callCtx := ctx
					assessed, offered := acceptance, delivery
					records := []outcome.EvidenceRecord{finding}
					switch fault {
					case "cancelled":
						cancelled, cancel := context.WithCancel(ctx)
						cancel()
						callCtx = cancelled
					case "invalid_acceptance":
						assessed = outcome.AcceptanceRecord{}
					case "missing_evidence_batch":
						records = nil
					case "invalid_delivery":
						offered = outcome.DeliveryRecord{}
					default:
						path := filepath.Join(stateRoot, "runs", run.ID(), "evidence-evidence-1.json")
						original, err := os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() {
							if err := os.WriteFile(path, original, 0600); err != nil {
								t.Fatal(err)
							}
						})
						if fault == "missing_evidence_file" {
							err = os.Remove(path)
						} else {
							err = os.WriteFile(path, []byte(`{}`), 0600)
						}
						if err != nil {
							t.Fatal(err)
						}
					}
					if err := publish(callCtx, assessed, records, offered); err == nil {
						t.Fatal("invalid publication succeeded")
					}
					for _, name := range []string{"acceptance-acceptance-1.json", fmt.Sprintf("delivery-%s-v%020d.json", delivery.ID(), delivery.Version())} {
						if _, err := os.Stat(filepath.Join(stateRoot, "runs", run.ID(), name)); !os.IsNotExist(err) {
							t.Fatalf("invalid publication staged %s: %v", name, err)
						}
					}
					loaded, err := store.LoadRun(workGovernor, run.ID())
					if err != nil || loaded.Version() != run.Version() || loaded.Status() != work.RunRunning {
						t.Fatalf("invalid publication changed current work: %+v %v", loaded, err)
					}
				})
			}
			if interrupted {
				// A directory at the commit destination blocks only the final Run write.
				// Exercise the production publisher, not a second candidate-save API.
				commitPath := filepath.Join(stateRoot, "runs", run.ID(), fmt.Sprintf("run-v%020d.json", completed.Version()))
				if err := os.Mkdir(commitPath, 0700); err != nil {
					t.Fatal(err)
				}
				if err := publish(ctx, acceptance, []outcome.EvidenceRecord{finding}, delivery); err == nil {
					t.Fatal("blocked Run commit unexpectedly succeeded")
				}
				pendingPath := filepath.Join(stateRoot, "runs", run.ID(), fmt.Sprintf("delivery-%s-v%020d.json", delivery.ID(), delivery.Version()))
				pending, err := os.ReadFile(pendingPath)
				if err != nil {
					t.Fatalf("publisher did not reach the Delivery write: %v", err)
				}
				loaded, err := store.LoadRun(workGovernor, run.ID())
				if err != nil || loaded.Status() != work.RunRunning || len(loaded.DeliveryRecordIDs()) != 0 || loaded.AcceptanceID() != "" {
					t.Fatalf("uncommitted result became authoritative: %+v, %v", loaded, err)
				}
				if err := os.Remove(commitPath); err != nil {
					t.Fatal(err)
				}
				store = state.NewStore(stateRoot)
				t.Run("conflicting_pending_acceptance", func(t *testing.T) {
					path := filepath.Join(stateRoot, "runs", run.ID(), "acceptance-acceptance-1.json")
					original, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.WriteFile(path, original, 0600); err != nil {
							t.Fatal(err)
						}
					})
					conflicting := append(append([]byte(nil), original...), '\n')
					if err := os.WriteFile(path, conflicting, 0600); err != nil {
						t.Fatal(err)
					}
					if err := publish(ctx, acceptance, []outcome.EvidenceRecord{finding}, delivery); err == nil {
						t.Fatal("retry replaced a different pending Acceptance")
					}
					got, err := os.ReadFile(path)
					if err != nil || !bytes.Equal(got, conflicting) {
						t.Fatalf("rejected retry changed pending Acceptance bytes: %v", err)
					}
					loaded, err := store.LoadRun(workGovernor, run.ID())
					if err != nil || loaded.Version() != run.Version() {
						t.Fatalf("conflicting Acceptance published the Run: %+v %v", loaded, err)
					}
				})
				conflicting := append(append([]byte(nil), pending...), '\n')
				if err := os.WriteFile(pendingPath, conflicting, 0600); err != nil {
					t.Fatal(err)
				}
				if err := publish(ctx, acceptance, []outcome.EvidenceRecord{finding}, delivery); err == nil {
					t.Fatal("retry replaced a different pending Delivery")
				}
				got, err := os.ReadFile(pendingPath)
				if err != nil || !bytes.Equal(got, conflicting) {
					t.Fatalf("rejected retry changed pending bytes: %v", err)
				}
				loaded, err = store.LoadRun(workGovernor, run.ID())
				if err != nil || loaded.Version() != run.Version() {
					t.Fatalf("conflicting retry published the Run: %+v, %v", loaded, err)
				}
				if err := os.WriteFile(pendingPath, pending, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := publish(ctx, acceptance, []outcome.EvidenceRecord{finding}, delivery); err != nil {
				t.Fatal(err)
			}
			loadedRun, err := store.LoadRun(workGovernor, "run-1")
			if err != nil || loadedRun.Status() != work.RunCompleted || len(loadedRun.DeliveryRecordIDs()) != 1 {
				t.Fatalf("LoadRun = %#v, %v", loadedRun, err)
			}

			loadedEvidence, err := store.LoadEvidence(outcomeGovernor, workGovernor, "run-1", "evidence-1")
			if err != nil || loadedEvidence.CandidateHash() != finished.CandidateHash() {
				t.Fatalf("LoadEvidence = %#v, %v", loadedEvidence, err)
			}
			loadedAcceptance, err := store.LoadAcceptance(outcomeGovernor, workGovernor, "run-1", "acceptance-1")
			if err != nil || loadedAcceptance.Strength() != outcome.Verified {
				t.Fatalf("LoadAcceptance = %#v, %v", loadedAcceptance, err)
			}
			t.Run("evidence_identity_and_authentication", func(t *testing.T) {
				path := filepath.Join(stateRoot, "runs", run.ID(), "evidence-evidence-1.json")
				original, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.WriteFile(path, original, 0600); err != nil {
						t.Fatal(err)
					}
				})
				other, err := outcomeGovernor.RecordHarnessFinding("other-evidence", contract, run, finished, outcome.Finding{
					ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
				})
				if err != nil {
					t.Fatal(err)
				}
				misnamed, err := json.Marshal(other)
				if err != nil {
					t.Fatal(err)
				}
				for _, data := range [][]byte{misnamed, []byte(`{}`)} {
					if err := os.WriteFile(path, data, 0600); err != nil {
						t.Fatal(err)
					}
					if _, err := store.LoadEvidence(outcomeGovernor, workGovernor, run.ID(), finding.ID()); err == nil {
						t.Fatal("single-record lookup accepted misnamed or unauthenticated evidence")
					}
					if _, err := store.LoadAttemptEvidence(outcomeGovernor, workGovernor, run.ID(), 1); err == nil {
						t.Fatal("attempt lookup accepted misnamed or unauthenticated evidence")
					}
					if _, err := store.LoadAcceptance(outcomeGovernor, workGovernor, run.ID(), acceptance.ID()); err == nil {
						t.Fatal("acceptance lookup accepted misnamed or unauthenticated evidence")
					}
					if _, _, _, err := store.LoadRunOutcome(outcomeGovernor, workGovernor, loadedRun); err == nil {
						t.Fatal("combined lookup accepted misnamed or unauthenticated evidence")
					}
				}
			})
			loadedDelivery, err := store.LoadDelivery(outcomeGovernor, workGovernor, "run-1", "delivery-1")
			if err != nil || loadedDelivery.Status() != outcome.DeliveryCandidate {
				t.Fatalf("LoadDelivery = %#v, %v", loadedDelivery, err)
			}
			expectedEvidence := []outcome.EvidenceRecord{loadedEvidence}
			checkCombined := func() {
				t.Helper()
				d, a, evidence, err := store.LoadRunOutcome(outcomeGovernor, workGovernor, loadedRun)
				if err != nil || d == nil || a == nil || !reflect.DeepEqual(*d, loadedDelivery) ||
					!reflect.DeepEqual(*a, loadedAcceptance) || !reflect.DeepEqual(evidence, expectedEvidence) {
					t.Fatalf("combined lookup differs from independent records: delivery=%+v acceptance=%+v evidence=%+v err=%v", d, a, evidence, err)
				}
			}
			checkCombined()
			t.Run("fresh_evidence_and_missing_acceptance_reference", func(t *testing.T) {
				progress, err := outcomeGovernor.RecordExecutionFact("progress-1", contract, run, finished, execution.NewWorkerMessageFact("public progress"))
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SaveEvidence(ctx, contract, loadedRun, finished, progress); err != nil {
					t.Fatal(err)
				}
				progressPath := filepath.Join(stateRoot, "runs", run.ID(), "evidence-progress-1.json")
				t.Cleanup(func() {
					if err := os.Remove(progressPath); err != nil {
						t.Error(err)
					}
					expectedEvidence = expectedEvidence[:1]
				})
				expectedEvidence = append(expectedEvidence, progress)
				// Newly saved progress is displayed but does not change the acceptance.
				checkCombined()
				path := filepath.Join(stateRoot, "runs", run.ID(), "evidence-evidence-1.json")
				original, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.WriteFile(path, original, 0600); err != nil {
						t.Error(err)
					}
				})
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if _, _, _, err := store.LoadRunOutcome(outcomeGovernor, workGovernor, loadedRun); err == nil {
					t.Fatal("combined lookup reused a previous read after required evidence disappeared")
				}
				if err := os.WriteFile(path, original, 0600); err != nil {
					t.Fatal(err)
				}
				checkCombined()
			})
			if _, _, _, err := store.LoadRunOutcome(outcomeGovernor, workGovernor, run); err == nil {
				t.Fatal("combined lookup accepted an outdated Run")
			}
			for _, version := range []uint64{1, 2} {
				t.Run(fmt.Sprintf("attempt_history_v%d", version), func(t *testing.T) {
					path := filepath.Join(stateRoot, "runs", run.ID(), fmt.Sprintf("attempt-%04d-v%020d.json", finished.Sequence(), version))
					original, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.WriteFile(path, original, 0600); err != nil {
							t.Fatal(err)
						}
					})
					if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
						t.Fatal(err)
					}
					if _, err := store.LoadAcceptance(outcomeGovernor, workGovernor, run.ID(), acceptance.ID()); err == nil {
						t.Fatal("Acceptance accepted unauthenticated Attempt history")
					}
					if _, err := store.LoadDelivery(outcomeGovernor, workGovernor, run.ID(), delivery.ID()); err == nil {
						t.Fatal("Delivery accepted unauthenticated Attempt history")
					}
					if _, _, _, err := store.LoadRunOutcome(outcomeGovernor, workGovernor, loadedRun); err == nil {
						t.Fatal("combined lookup accepted unauthenticated Attempt history")
					}
				})
			}
			planned, err := outcomeGovernor.PlanApplication(loadedDelivery, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveDelivery(ctx, loadedDelivery, planned); err != nil {
				t.Fatal(err)
			}
			delivered, err := outcomeGovernor.ConfirmDelivery(planned)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveDelivery(ctx, planned, delivered); err != nil {
				t.Fatal(err)
			}
			loadedDelivery, err = store.LoadDelivery(outcomeGovernor, workGovernor, "run-1", "delivery-1")
			checkCombined()
			if err != nil || loadedDelivery.Status() != outcome.Delivered || loadedDelivery.Strength() != outcome.Verified {
				t.Fatalf("LoadDelivery successor = %#v, %v", loadedDelivery, err)
			}
			for _, corruption := range []struct {
				name        string
				version     uint64
				missing     bool
				replacement string
			}{
				{"missing_initial", 1, true, ""},
				{"missing_middle", 2, true, ""},
				{"corrupt_initial", 1, false, ""},
				{"corrupt_middle", 2, false, ""},
				{"corrupt_latest", 3, false, ""},
				{"signed_wrong_version", 2, false, "version"},
				{"signed_wrong_identity", 1, false, "identity"},
				{"signed_forked_middle", 2, false, "predecessor"},
			} {
				t.Run(corruption.name, func(t *testing.T) {
					path := filepath.Join(stateRoot, "runs", run.ID(), fmt.Sprintf("delivery-%s-v%020d.json", delivery.ID(), corruption.version))
					original, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.WriteFile(path, original, 0600); err != nil {
							t.Fatal(err)
						}
					})
					if corruption.replacement != "" {
						replacement := delivery
						switch corruption.replacement {
						case "identity":
							replacement, err = outcomeGovernor.OfferCandidate("different-delivery", completed, finished, candidate, acceptance, nil)
						case "predecessor":
							replacement, err = outcomeGovernor.PlanApplication(delivery, []work.CandidateChange{{
								Path: "other.txt", Kind: work.ChangeCreate, CandidateHash: "sha256:other", Mode: 0600,
							}})
						}
						if err != nil {
							t.Fatal(err)
						}
						data, encodeErr := json.Marshal(replacement)
						if encodeErr != nil {
							t.Fatal(encodeErr)
						}
						err = os.WriteFile(path, data, 0600)
					} else if corruption.missing {
						err = os.Remove(path)
					} else {
						changed := bytes.Replace(original, []byte("delivery-1"), []byte("delivery-2"), 1)
						if bytes.Equal(original, changed) {
							t.Fatal("fixture did not change authenticated identity")
						}
						err = os.WriteFile(path, changed, 0600)
					}
					if err != nil {
						t.Fatal(err)
					}
					_, err = store.LoadDelivery(outcomeGovernor, workGovernor, run.ID(), delivery.ID())
					if err == nil {
						t.Fatal("incomplete or unauthenticated history was accepted")
					}
					if corruption.replacement != "" {
						want := "Delivery path does not match record identity"
						if corruption.replacement == "predecessor" {
							want = "Delivery successor"
						}
						if !strings.Contains(err.Error(), want) {
							t.Fatalf("wrong history check rejected signed fixture: %v", err)
						}
					}
				})
			}
			if _, err := store.LoadDelivery(outcomeGovernor, workGovernor, run.ID(), delivery.ID()); err != nil {
				t.Fatalf("restored history cannot be loaded: %v", err)
			}
		})
	}
}

func TestStoreLoadsAuthenticatedEvidenceByHistoricalAttempt(t *testing.T) {
	ctx := context.Background()
	governor, _, contract, run, attempt1, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt1, grant); err != nil {
		t.Fatal(err)
	}
	outcomeGovernor := outcome.NewGovernor()

	failed1, _ := governor.FailAttempt(run, attempt1, "same edit failed", time.Unix(101, 0).UTC())
	blocked1, _ := governor.BlockRun(run, "execution did not finish", time.Unix(101, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run, attempt1, failed1, blocked1); err != nil {
		t.Fatal(err)
	}
	firstEvidence, err := outcomeGovernor.RecordExecutionFact(
		"failure-1", contract, blocked1, failed1, execution.NewExecutionErrorFact(assertionError("same edit failed")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked1, failed1, firstEvidence); err != nil {
		t.Fatal(err)
	}

	run2, attempt2, _ := governor.ResumeRun(blocked1, time.Unix(102, 0).UTC())
	if err := store.SaveResumption(ctx, blocked1, run2, attempt2); err != nil {
		t.Fatal(err)
	}
	failed2, _ := governor.FailAttempt(run2, attempt2, "same edit failed", time.Unix(103, 0).UTC())
	blocked2, _ := governor.BlockRun(run2, "execution did not finish", time.Unix(103, 0).UTC())
	if err := store.SaveFailureAndBlock(ctx, run2, attempt2, failed2, blocked2); err != nil {
		t.Fatal(err)
	}
	secondEvidence, err := outcomeGovernor.RecordExecutionFact(
		"failure-2", contract, blocked2, failed2, execution.NewExecutionErrorFact(assertionError("same edit failed")),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked2, failed2, secondEvidence); err != nil {
		t.Fatal(err)
	}
	diagnosis := outcome.RepairDiagnosis{
		Scope: outcome.RepairLocal, Explanation: "the same bounded edit failed", NextStep: "rebuild that edit",
		FailureFingerprint: "sha256:abc", AttemptIDs: []string{failed1.ID(), failed2.ID()},
		Metrics: outcome.PatchMetrics{SameFailureCount: 2}, EvidenceIDs: []string{firstEvidence.ID(), secondEvidence.ID()},
	}
	diagnosisEvidence, err := outcomeGovernor.RecordRepairDiagnosis("diagnosis-1", contract, blocked2, failed2, diagnosis)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEvidence(ctx, contract, blocked2, failed2, diagnosisEvidence); err != nil {
		t.Fatal(err)
	}

	loadedFirst, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), 1)
	if err != nil || len(loadedFirst) != 1 || loadedFirst[0].ID() != "failure-1" {
		t.Fatalf("Attempt 1 Evidence = %+v, %v", loadedFirst, err)
	}
	loadedSecond, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), 2)
	if err != nil || len(loadedSecond) != 2 {
		t.Fatalf("Attempt 2 Evidence = %+v, %v", loadedSecond, err)
	}
	loadedDiagnosis, ok := loadedSecond[0].RepairDiagnosis()
	if !ok {
		loadedDiagnosis, ok = loadedSecond[1].RepairDiagnosis()
	}
	if !ok || loadedDiagnosis.Scope != outcome.RepairLocal || loadedDiagnosis.AttemptIDs[0] != failed1.ID() {
		t.Fatalf("restored diagnosis = %+v, %v", loadedDiagnosis, ok)
	}
	for _, sequences := range [][]int{{1, 2}, {2, 1}, {1, 2, 1}} {
		batch, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), sequences...)
		if err != nil || len(batch) != 3 {
			t.Fatalf("batch %v = %+v, %v", sequences, batch, err)
		}
		for i, expected := range []outcome.EvidenceRecord{diagnosisEvidence, firstEvidence, secondEvidence} {
			if batch[i].ID() != expected.ID() || batch[i].AttemptID() != expected.AttemptID() {
				t.Fatalf("batch changed Evidence identity or order: %+v", batch)
			}
		}
	}
	for _, sequences := range [][]int{nil, {0}, {1, -1}, {1, 3}} {
		if _, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), sequences...); err == nil {
			t.Fatalf("invalid batch accepted: %v", sequences)
		}
	}
	// Filtering to an earlier Attempt must not hide corrupted later evidence.
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), "evidence-failure-2.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, sequences := range [][]int{{1}, {1, 2}} {
		if _, err := store.LoadAttemptEvidence(outcomeGovernor, governor, run.ID(), sequences...); err == nil {
			t.Fatalf("batch %v accepted corrupt Evidence", sequences)
		}
	}
}

func TestAttemptEvidenceRetainsLexicalOrderAndIgnoresNonRecords(t *testing.T) {
	ctx := context.Background()
	wg, _, contract, run, attempt, grant := newRecords(t, "run-1")
	root := t.TempDir()
	store := state.NewStore(root)
	if err := store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		t.Fatal(err)
	}
	og := outcome.NewGovernor()
	for _, id := range []string{"item-2", "item-10", "item-1"} {
		record, err := og.RecordExecutionFact(id, contract, run, attempt, execution.NewExecutionErrorFact(assertionError("observed failure")))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveEvidence(ctx, contract, run, attempt, record); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"notes.txt", "evidence-uncommitted.json.tmp"} {
		if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), name), []byte("not a record"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "runs", run.ID(), "evidence-directory.json"), 0700); err != nil {
		t.Fatal(err)
	}
	records, err := store.LoadAttemptEvidence(og, wg, run.ID(), 1)
	if err != nil || len(records) != 3 {
		t.Fatalf("ordered evidence: %+v %v", records, err)
	}
	for i, id := range []string{"item-1", "item-10", "item-2"} {
		if records[i].ID() != id {
			t.Fatalf("evidence %d: got %q, want %q", i, records[i].ID(), id)
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "runs", run.ID(), "evidence-item-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "runs", run.ID(), "evidence-alias.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadAttemptEvidence(og, wg, run.ID(), 1); err == nil {
		t.Fatal("the same evidence was accepted under two filenames")
	}
}

type assertionError string

func (e assertionError) Error() string { return string(e) }
