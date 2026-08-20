package native

import (
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/graph"
)

func TestBuildTaskCollaborationBurstUsesDynamicResponsibilities(t *testing.T) {
	instance, err := graph.Start(graph.GraphTemplate{Version: "test", Nodes: []graph.NodeTemplate{{ID: "inspect", Kind: graph.NodeInspect, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "inspect"}}}, BurstPolicy: graph.DefaultBurstPolicy()}, graph.GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance.FrozenTaskHash = "0123456789abcdef"
	task := graph.FrozenTask{Goal: "fix", RevisionHash: "revision", WritePaths: []string{"app.go"}}
	burst, err := buildTaskCollaborationBurst(instance, task, graph.AssuranceA0, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if burstContainsRole(burst, graph.BurstL2) || burstContainsRole(burst, graph.BurstCritic) {
		t.Fatalf("A0 activated unnecessary roles: %+v", burst)
	}
	if burst.ExpiresAfterNode != "harness" {
		t.Fatalf("task burst did not expire at the implementation boundary: %+v", burst)
	}
	method := &adapter.MethodGraphResult{CapabilityNeed: "read an official format specification"}
	burst, err = buildTaskCollaborationBurst(instance, task, graph.AssuranceA2, true, method)
	if err != nil {
		t.Fatal(err)
	}
	if !burstContainsRole(burst, graph.BurstL2) || !burstContainsRole(burst, graph.BurstResearch) {
		t.Fatalf("A2 capability burst omitted needed roles: %+v", burst)
	}
}

func TestBuildRecoveryCollaborationBurstAddsIndependentCriticForA0(t *testing.T) {
	instance, err := graph.Start(graph.GraphTemplate{Version: "test", Nodes: []graph.NodeTemplate{{ID: "inspect", Kind: graph.NodeInspect, Role: graph.RoleAligner, Contract: graph.PromptContract{Role: graph.RoleAligner, OutputSchema: "inspect"}}}, BurstPolicy: graph.DefaultBurstPolicy()}, graph.GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	instance.FrozenTaskHash = "0123456789abcdef"
	burst, err := buildRecoveryCollaborationBurst(instance, graph.FrozenTask{Goal: "fix", RevisionHash: "revision"}, graph.AssuranceA0, graph.ActivationHarnessFailure, 1, []string{"harness"})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []graph.BurstRole{graph.BurstL1, graph.BurstL2, graph.BurstCritic} {
		if !burstContainsRole(burst, role) {
			t.Fatalf("recovery burst omitted %s: %+v", role, burst)
		}
	}
	if burst.ExpiresAfterNode != "checker" || burst.Event.Reason != graph.ActivationHarnessFailure {
		t.Fatalf("recovery burst metadata = %+v", burst)
	}
}

func TestBurstPacketsShareEvidenceWithoutSharingRoleContexts(t *testing.T) {
	burst, err := graph.BuildCollaborationBurst(graph.DefaultBurstPolicy(), "template", graph.ActivationEvent{ID: "task", Reason: graph.ActivationTaskClassified, TaskHash: "task-hash", RevisionHash: "revision", Assurance: graph.AssuranceA2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	packets, hashes, err := burstPackets(burst, graph.FrozenTask{Goal: "fix", RevisionHash: "revision", WritePaths: []string{"app.go"}}, burstContextHashes{L1: "l1", L2: "l2", L3: "l3"})
	if err != nil {
		t.Fatal(err)
	}
	if packets[graph.BurstL1].TaskHash == "" || hashes[graph.BurstL1] != "l1" || hashes[graph.BurstL2] != "l2" || hashes[graph.BurstL3] != "l3" {
		t.Fatalf("role context boundary not preserved: packets=%+v hashes=%+v", packets, hashes)
	}
	if packets[graph.BurstL1].Question == packets[graph.BurstL3].Question {
		t.Fatal("L1 and L3 received the same responsibility question")
	}
}

func TestBurstAuditRecordsOnlyActivatedRoles(t *testing.T) {
	burst, err := graph.BuildCollaborationBurst(graph.DefaultBurstPolicy(), "template", graph.ActivationEvent{ID: "task", Reason: graph.ActivationTaskClassified, TaskHash: "task-hash", RevisionHash: "revision", Assurance: graph.AssuranceA0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	audit := newBurstAudit(burst, "configured", map[graph.BurstRole]string{graph.BurstL1: "l1", graph.BurstL3: "l3", graph.BurstHarness: "h"})
	if _, ok := audit.Record("outcome-critic", graph.NodeReceipt{NodeID: "outcome-critic"}, "critic-session"); ok {
		t.Fatal("inactive critic created a burst receipt")
	}
	if _, ok := audit.Record("builder", graph.NodeReceipt{NodeID: "builder", OutputHash: "output"}, "worker-1"); !ok {
		t.Fatal("active L3 was not recorded")
	}
	if len(audit.Receipts()) != 1 {
		t.Fatalf("burst receipts = %+v", audit.Receipts())
	}
}
