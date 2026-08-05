package native

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestRunSnapshotUsesFinalBudgetAndOnlyExistingArtifacts(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "request", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("capability-record.json", map[string]string{"evidence_class": "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("research-context.json", map[string]string{"source": "attributed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("method-graph-proposal.json", map[string]string{"source": "l2"}); err != nil {
		t.Fatal(err)
	}
	budget := adapter.NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 10)
	for i := 0; i < 7; i++ {
		if err := budget.BeginRoleCall("role", ""); err != nil {
			t.Fatal(err)
		}
	}
	coordinator := &Coordinator{}
	coordinator.status = contract.AIPRunStatus{Version: contract.Version, RunID: store.Status.SessionID, State: contract.StateReady, Stage: "deliver"}
	if err := coordinator.writeRunSnapshot(store, budget, contract.DeliveryKeep); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store.Dir, "run-snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot contract.AIPRunSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Budget.Calls != 7 || snapshot.Status.Budget.Calls != 7 {
		t.Fatalf("snapshot budget is stale: %#v", snapshot)
	}
	if !slices.Contains(snapshot.ArtifactRefs, "capability-record.json") || !slices.Contains(snapshot.ArtifactRefs, "research-context.json") || !slices.Contains(snapshot.ArtifactRefs, "method-graph-proposal.json") || slices.Contains(snapshot.ArtifactRefs, "empirical-capability.json") {
		t.Fatalf("snapshot artifact references are not factual: %#v", snapshot.ArtifactRefs)
	}
}
