package native

import (
	"testing"

	"reasonix/internal/aip/graph"
)

func TestBurstAuditRegistryCreatesSeparateFailureBurst(t *testing.T) {
	instance, err := graph.Start(graph.GraphTemplate{Version: "test", Nodes: []graph.NodeTemplate{{ID: "inspect", Kind: graph.NodeInspect, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "inspect"}}}, BurstPolicy: graph.DefaultBurstPolicy()}, graph.GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance.FrozenTaskHash = "task-hash"
	task := graph.FrozenTask{Goal: "fix", RevisionHash: "revision"}
	execution := graph.ExecutionContract{WritePaths: []string{"app.go"}}
	initial, err := buildTaskCollaborationBurst(instance, task, graph.AssuranceA0, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := newBurstAuditRegistry(instance, task, execution, graph.AssuranceA0, initial, "configured-model", burstContextHashes{L1: "l1", L2: "l2", L3: "l3"}, map[graph.BurstRole]string{graph.BurstL1: "l1", graph.BurstL2: "l2", graph.BurstL3: "l3"})
	entry, recorded, created, packets, err := registry.Record("outcome-critic", graph.NodeReceipt{NodeID: "outcome-critic", EvidenceIDs: []string{"harness"}, OutputHash: "critic-output"}, "critic-session", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !recorded || created == nil || created.Event.Reason != graph.ActivationHarnessFailure || packets[graph.BurstCritic].BurstID != created.ID {
		t.Fatalf("failure critic was not recorded in a new evidence-triggered burst: entry=%+v created=%+v packets=%+v", entry, created, packets)
	}
	_, recorded, followUp, _, err := registry.Record("l1-arbitrate", graph.NodeReceipt{NodeID: "l1-arbitrate", EvidenceIDs: []string{"harness"}}, "l1-session", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if !recorded || followUp != nil || len(registry.Receipts()) != 2 {
		t.Fatalf("same recovery decision did not reuse its bounded burst: receipts=%+v followUp=%+v", registry.Receipts(), followUp)
	}
}

func TestBurstAuditRegistryMarksCheckerFailureSeparately(t *testing.T) {
	instance, err := graph.Start(graph.GraphTemplate{Version: "test", Nodes: []graph.NodeTemplate{{ID: "inspect", Kind: graph.NodeInspect, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "inspect"}}}, BurstPolicy: graph.DefaultBurstPolicy()}, graph.GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance.FrozenTaskHash = "task-hash"
	task := graph.FrozenTask{Goal: "fix", RevisionHash: "revision"}
	initial, err := buildTaskCollaborationBurst(instance, task, graph.AssuranceA1, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := newBurstAuditRegistry(instance, task, graph.ExecutionContract{}, graph.AssuranceA1, initial, "configured-model", burstContextHashes{}, nil)
	_, recorded, created, _, err := registry.Record("outcome-critic", graph.NodeReceipt{NodeID: "outcome-critic", EvidenceIDs: []string{"checker"}}, "critic-session", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if !recorded || created == nil || created.Event.Reason != graph.ActivationCheckerFailure {
		t.Fatalf("checker failure did not create a checker-specific burst: %+v", created)
	}
}
