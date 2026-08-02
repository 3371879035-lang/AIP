package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"reasonix/internal/aip/contract"
)

func AcceptSession(ctx context.Context, store *SessionStore) (DeliveryReceipt, error) {
	if store.Status.State != contract.StateReady {
		return DeliveryReceipt{}, fmt.Errorf("session is %s, not ready", store.Status.State)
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
	if err := store.Transition(contract.StateAccepted, "delivery.accepted", filepath.Base(receiptPath), receipt.AfterSnapshotSHA256); err != nil {
		_ = RollbackDelivery(store.Status.ProjectRoot, receipt)
		return DeliveryReceipt{}, fmt.Errorf("state could not be saved; delivery rolled back: %w", err)
	}
	return receipt, nil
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
