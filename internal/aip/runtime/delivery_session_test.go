package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func TestAcceptSessionAllowsEvidenceBoundA4ManualApproval(t *testing.T) {
	store := makeA4ManualDeliverySession(t)
	receipt, err := AcceptSession(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.State != contract.StateAccepted || receipt.AfterSnapshotSHA256 == "" {
		t.Fatalf("manual delivery was not accepted: state=%s receipt=%+v", store.Status.State, receipt)
	}
	data, err := os.ReadFile(filepath.Join(store.Status.ProjectRoot, "app.txt"))
	if err != nil || strings.ReplaceAll(string(data), "\r\n", "\n") != "good\n" {
		t.Fatalf("manual delivery content=%q err=%v", data, err)
	}
	events, err := store.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 2 || events[len(events)-2].Type != "delivery.manual_approved" || events[len(events)-1].Type != "delivery.accepted" {
		t.Fatalf("manual acceptance events=%+v", events)
	}
}

func TestAcceptSessionRejectsOtherHumanReviewAndTamperedA4Evidence(t *testing.T) {
	store := makeA4ManualDeliverySession(t)
	store.Status.StopReason = "checker-needs_human_review"
	if _, err := AcceptSession(context.Background(), store); err == nil {
		t.Fatal("non-A4 human review was accepted")
	}

	store = makeA4ManualDeliverySession(t)
	writeGraphReceipt(t, store, "graph-receipt-checker.json", graph.NodeReceipt{
		NodeID: "checker", Role: graph.RoleChecker, Status: graph.Passed,
		Signals: map[string]string{"checker_passed": "false"},
	})
	if _, err := AcceptSession(context.Background(), store); err == nil {
		t.Fatal("A4 delivery with a failing Checker receipt was accepted")
	}
	data, _ := os.ReadFile(filepath.Join(store.Status.ProjectRoot, "app.txt"))
	if strings.ReplaceAll(string(data), "\r\n", "\n") != "bad\n" {
		t.Fatal("rejected A4 delivery modified the source project")
	}
}

func makeA4ManualDeliverySession(t *testing.T) *SessionStore {
	t.Helper()
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "app.txt"), []byte("good\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch, _, err := workspace.CanonicalDiff()
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewSessionStore(t.TempDir(), "manual A4 delivery", source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("source-snapshot.json", workspace.SourceSnapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("verification-commands.json", []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Write("delivery.diff", patch); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteJSON("assurance-level.json", manualAcceptanceAssurance{Level: "A4"}); err != nil {
		t.Fatal(err)
	}
	writeGraphReceipt(t, store, "graph-receipt-harness.json", graph.NodeReceipt{
		NodeID: "harness", Role: graph.RoleHarness, Status: graph.Passed,
		Signals: map[string]string{"verified": "true"},
	})
	writeGraphReceipt(t, store, "graph-receipt-checker.json", graph.NodeReceipt{
		NodeID: "checker", Role: graph.RoleChecker, Status: graph.Passed,
		Signals: map[string]string{"checker_passed": "true"},
	})
	report := graph.L1DeliveryReport{
		Claims:      []graph.DeliveryClaim{{Statement: "tests passed", Status: graph.ClaimVerified, EvidenceIDs: []string{"harness", "checker"}}},
		EvidenceIDs: []string{"harness", "checker"},
	}
	if _, err := store.WriteJSON("l1-delivery-report.json", report); err != nil {
		t.Fatal(err)
	}
	writeGraphReceipt(t, store, "graph-receipt-l1-delivery-report.json", graph.NodeReceipt{
		NodeID: "l1-delivery-report", Role: graph.RoleAligner, Status: graph.Passed,
		OutputHash: graph.HashJSONOrEmpty(report), EvidenceIDs: []string{"harness", "checker"},
		Signals: map[string]string{"claims_valid": "true"},
	})
	writeGraphReceipt(t, store, "graph-receipt-deliver.json", graph.NodeReceipt{
		NodeID: "deliver", Role: graph.RoleHarness, Status: graph.Blocked,
		StopReason: "assurance-a4-manual-acceptance-required",
	})
	sum := sha256.Sum256(patch)
	store.Status.State = contract.StateNeedsHumanReview
	store.Status.CurrentNode = "deliver"
	store.Status.StopReason = "assurance-a4-manual-acceptance-required"
	store.Status.PatchSHA256 = hex.EncodeToString(sum[:])
	if err := store.writeStatusLocked(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSessionStore(store.Home, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return reopened
}

func writeGraphReceipt(t *testing.T, store *SessionStore, name string, receipt graph.NodeReceipt) {
	t.Helper()
	if _, err := store.WriteJSON(name, receipt); err != nil {
		t.Fatal(err)
	}
}
