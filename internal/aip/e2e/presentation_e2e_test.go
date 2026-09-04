package e2e_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/work"
)

func TestScenarioG_PresentationCannotPromoteOrMutateWorkerClaims(t *testing.T) {
	wrong := "{\n  \"name\": \"sample\",\n  \"export\": {\"enabled\": false, \"directory\": \"wrong\"},\n  \"retention_days\": 14\n}\n"
	result := runWorkerOwnershipScenario(t, newScriptedEngine(t, engineScript{
		Content: wrong, WorkerMessage: falseCompletionClaim,
	}))
	run, err := result.store.LoadRun(result.workGovernor, result.receipt.RunID)
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := result.store.LoadAcceptance(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.AcceptanceID)
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := result.store.LoadDelivery(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, result.receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	evidence := make([]outcome.EvidenceRecord, 0, len(result.receipt.EvidenceIDs))
	for _, id := range result.receipt.EvidenceIDs {
		record, loadErr := result.store.LoadEvidence(result.outcomeGovernor, result.workGovernor, result.receipt.RunID, id)
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		evidence = append(evidence, record)
	}
	before := marshalRecords(t, run, acceptance, delivery, evidence)

	view, err := presentation.Project(run, acceptance.Strength(), &delivery, result.receipt.EvidenceIDs)
	if err != nil {
		t.Fatal(err)
	}
	after := marshalRecords(t, run, acceptance, delivery, evidence)
	if !reflect.DeepEqual(after, before) {
		t.Fatal("Presentation mutated authoritative records")
	}
	if view.State != string(work.RunBlocked) || view.Verification != outcome.Unverified || view.Candidate == "" {
		t.Fatalf("view promoted failed work: %+v", view)
	}
	visible := strings.Join(append([]string{view.State, view.Summary, view.RequiredNext}, view.Limits...), " ")
	for _, forbidden := range []string{falseCompletionClaim, "Host", "Harness", "Candidate", "Checker", "method-work-failed"} {
		if strings.Contains(visible, forbidden) {
			t.Fatalf("default view leaked %q: %s", forbidden, visible)
		}
	}
}

func marshalRecords(t *testing.T, records ...any) [][]byte {
	t.Helper()
	result := make([][]byte, len(records))
	for index, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		result[index] = data
	}
	return result
}
