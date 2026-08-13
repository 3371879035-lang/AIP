package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func AcceptSession(ctx context.Context, store *SessionStore) (DeliveryReceipt, error) {
	manualA4 := store.Status.State == contract.StateNeedsHumanReview
	if store.Status.State != contract.StateReady && !manualA4 {
		return DeliveryReceipt{}, fmt.Errorf("session is %s, not ready", store.Status.State)
	}
	if manualA4 {
		if err := validateA4ManualAcceptance(store); err != nil {
			return DeliveryReceipt{}, fmt.Errorf("session is not eligible for A4 manual acceptance: %w", err)
		}
	}
	var snapshot ProjectSnapshot
	if err := readSessionJSON(store, "source-snapshot.json", &snapshot); err != nil {
		return DeliveryReceipt{}, err
	}
	var commands []CommandSpec
	if err := readSessionJSON(store, "verification-commands.json", &commands); err != nil {
		return DeliveryReceipt{}, err
	}
	patch, err := os.ReadFile(filepath.Join(store.Dir, "delivery.diff"))
	if err != nil {
		return DeliveryReceipt{}, fmt.Errorf("read delivery.diff: %w", err)
	}
	receipt, err := ApplyDelivery(ctx, store.Status.ProjectRoot, snapshot, patch, commands, filepath.Join(store.Dir, "delivery-backup"))
	if err != nil {
		return DeliveryReceipt{}, err
	}
	receiptPath, err := store.WriteJSON("delivery-receipt.json", receipt)
	if err != nil {
		_ = RollbackDelivery(store.Status.ProjectRoot, receipt)
		return DeliveryReceipt{}, fmt.Errorf("receipt could not be saved; delivery rolled back: %w", err)
	}
	if manualA4 {
		if err := store.Transition(contract.StateReady, "delivery.manual_approved", "graph-receipt-deliver.json", "A4 delivery explicitly accepted after evidence validation"); err != nil {
			_ = RollbackDelivery(store.Status.ProjectRoot, receipt)
			return DeliveryReceipt{}, fmt.Errorf("manual acceptance could not be saved; delivery rolled back: %w", err)
		}
	}
	if err := store.Transition(contract.StateAccepted, "delivery.accepted", filepath.Base(receiptPath), receipt.AfterSnapshotSHA256); err != nil {
		_ = RollbackDelivery(store.Status.ProjectRoot, receipt)
		return DeliveryReceipt{}, fmt.Errorf("state could not be saved; delivery rolled back: %w", err)
	}
	return receipt, nil
}

type manualAcceptanceAssurance struct {
	Level string `json:"level"`
}

func validateA4ManualAcceptance(store *SessionStore) error {
	if store.Status.CurrentNode != "deliver" || store.Status.StopReason != "assurance-a4-manual-acceptance-required" {
		return errors.New("session did not stop at the A4 delivery gate")
	}
	var assurance manualAcceptanceAssurance
	if err := readSessionJSON(store, "assurance-level.json", &assurance); err != nil {
		return err
	}
	if assurance.Level != string(graph.AssuranceA4) {
		return fmt.Errorf("assurance level is %q, not A4", assurance.Level)
	}

	harness, err := readNodeReceipt(store, "graph-receipt-harness.json", "harness")
	if err != nil {
		return err
	}
	if harness.Status != graph.Passed || harness.Signals["verified"] != "true" {
		return errors.New("Harness did not publish verified evidence")
	}
	checker, err := readNodeReceipt(store, "graph-receipt-checker.json", "checker")
	if err != nil {
		return err
	}
	if checker.Status != graph.Passed || checker.Signals["checker_passed"] != "true" {
		return errors.New("Checker did not pass")
	}
	l1, err := readNodeReceipt(store, "graph-receipt-l1-delivery-report.json", "l1-delivery-report")
	if err != nil {
		return err
	}
	if l1.Status != graph.Passed || l1.Signals["claims_valid"] != "true" || !containsAll(l1.EvidenceIDs, "harness", "checker") {
		return errors.New("L1 delivery claims are not evidence-bound")
	}
	var report graph.L1DeliveryReport
	if err := readSessionJSON(store, "l1-delivery-report.json", &report); err != nil {
		return err
	}
	if graph.HashJSONOrEmpty(report) != l1.OutputHash {
		return errors.New("L1 delivery report hash does not match its node receipt")
	}
	if err := graph.ValidateClaimSet(report, []graph.ClaimEvidence{
		{ID: "harness", Kind: "harness", SupportsVerified: true},
		{ID: "checker", Kind: "checker", SupportsVerified: true},
	}); err != nil {
		return fmt.Errorf("L1 ClaimSet is invalid: %w", err)
	}
	deliver, err := readNodeReceipt(store, "graph-receipt-deliver.json", "deliver")
	if err != nil {
		return err
	}
	if deliver.Status != graph.Blocked || deliver.StopReason != "assurance-a4-manual-acceptance-required" {
		return errors.New("delivery receipt is not an A4 manual gate")
	}

	patch, err := os.ReadFile(filepath.Join(store.Dir, "delivery.diff"))
	if err != nil {
		return fmt.Errorf("read delivery.diff: %w", err)
	}
	sum := sha256.Sum256(patch)
	if strings.TrimSpace(store.Status.PatchSHA256) == "" || !strings.EqualFold(store.Status.PatchSHA256, hex.EncodeToString(sum[:])) {
		return errors.New("delivery patch hash does not match the frozen session status")
	}
	return nil
}

func readNodeReceipt(store *SessionStore, name, nodeID string) (graph.NodeReceipt, error) {
	var receipt graph.NodeReceipt
	if err := readSessionJSON(store, name, &receipt); err != nil {
		return graph.NodeReceipt{}, err
	}
	if receipt.NodeID != nodeID {
		return graph.NodeReceipt{}, fmt.Errorf("%s belongs to node %q, not %q", name, receipt.NodeID, nodeID)
	}
	return receipt, nil
}

func containsAll(values []string, required ...string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		seen[value] = true
	}
	for _, value := range required {
		if !seen[value] {
			return false
		}
	}
	return true
}

func RejectSession(store *SessionStore) error {
	if !CanTransition(store.Status.State, contract.StateRejected) {
		return fmt.Errorf("session in %s cannot be rejected", store.Status.State)
	}
	return store.Transition(contract.StateRejected, "delivery.rejected", "", "user rejected isolated result")
}

func RollbackSession(store *SessionStore) error {
	if store.Status.State != contract.StateAccepted {
		return fmt.Errorf("session is %s, not accepted", store.Status.State)
	}
	var receipt DeliveryReceipt
	if err := readSessionJSON(store, "delivery-receipt.json", &receipt); err != nil {
		return err
	}
	if err := RollbackDelivery(store.Status.ProjectRoot, receipt); err != nil {
		return err
	}
	if err := store.Transition(contract.StateRolledBack, "delivery.rolled_back", "delivery-receipt.json", receipt.BeforeSnapshotSHA256); err != nil {
		return fmt.Errorf("source restored but session state could not be saved: %w", err)
	}
	return nil
}

func readSessionJSON(store *SessionStore, name string, target any) error {
	data, err := os.ReadFile(filepath.Join(store.Dir, name))
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("parse %s: %w", name, err)
	}
	return nil
}
