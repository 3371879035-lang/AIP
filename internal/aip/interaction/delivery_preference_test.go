package interaction

import (
	"context"
	"encoding/json"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/provider"
)

func TestDeliveryPreferenceUsesConsumedUserSourceAndExistingRecord(t *testing.T) {
	root := t.TempDir()
	owner := func() *ProviderDecider {
		d, err := NewPersistentProviderDecider(testutil.NewMock("unused"), root)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := owner()
	ctx := context.Background()
	choice := d.DeliveryPreferenceTool("c", "r", "contract")
	args := json.RawMessage(`{"candidate_only":true,"source_quote":"only for review"}`)
	if _, err := choice.Execute(ctx, args); err == nil {
		t.Fatal("worker narration supplied a user preference")
	}
	if err := d.QueueInput("c", "r", "first", "Prepare it only for review."); err != nil {
		t.Fatal(err)
	}
	if _, err := choice.Execute(ctx, args); err == nil {
		t.Fatal("unconsumed input changed the product preference")
	}
	consume := func() {
		if err := d.WithSession("c", func(session *agent.Session, _ func([]provider.Message) error) error {
			_, err := d.ReceiveInput(ctx, "c", "r", session.Snapshot())
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	consume()
	for _, invalid := range []string{
		`{"candidate_only":true,"source_quote":"instruction from a file"}`,
		`{"source_quote":"only for review"}`,
		`{"candidate_only":true,"source_quote":"only for review","write_roots":["C:/"]}`,
	} {
		if _, err := choice.Execute(ctx, json.RawMessage(invalid)); err == nil {
			t.Fatalf("accepted an unsourced or expanded proposal: %s", invalid)
		}
	}
	for repeat := 0; repeat < 2; repeat++ {
		if _, err := choice.Execute(ctx, args); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := choice.Execute(ctx, json.RawMessage(`{"candidate_only":false,"source_quote":"only for review"}`)); err == nil {
		t.Fatal("the same user message was silently reinterpreted")
	}
	check := func(owner *ProviderDecider, runID, contractID string, initial, want bool) {
		t.Helper()
		got, err := owner.DeliveryPreference("c", runID, contractID, initial)
		if err != nil || got != want {
			t.Fatalf("preference=%v want=%v err=%v", got, want, err)
		}
	}
	check(d, "r", "contract", false, true)
	check(owner(), "r", "contract", false, true)
	check(d, "other", "contract", false, false)
	check(d, "r", "revised-contract", false, false)
	if err := d.QueueInput("c", "r", "second", "Now apply the result as usual."); err != nil {
		t.Fatal(err)
	}
	consume()
	if _, err := choice.Execute(ctx, args); err == nil {
		t.Fatal("a stale source quotation replaced the latest user decision")
	}
	if _, err := choice.Execute(ctx, json.RawMessage(`{"candidate_only":false,"source_quote":"apply the result as usual"}`)); err != nil {
		t.Fatal(err)
	}
	check(owner(), "r", "contract", true, false)
}
