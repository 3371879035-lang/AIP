package memory

import (
	"context"
	"testing"
)

func TestRememberCannotOverwriteLockedAIPFeedbackProjection(t *testing.T) {
	store := Store{Dir: t.TempDir()}
	result, err := store.SaveWithOptions(Memory{
		Name: "aip-preference-concise", Description: "AIP confirmed preference", Type: TypeFeedback,
		ManagedBy: "aip", SourceID: "candidate-1", SourceHash: "hash", Locked: true, Body: "Keep delivery concise.",
	}, SaveOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewRememberTool(store).Execute(context.Background(), []byte(`{"id":"`+result.Memory.ID+`","expected_revision":1,"description":"overwrite","body":"model controlled"}`)); err == nil {
		t.Fatal("remember tool overwrote a locked AIP projection")
	}
	loaded, ok := store.Read(result.Memory.ID)
	if !ok || !loaded.Locked || loaded.SourceID != "candidate-1" || loaded.Body != "Keep delivery concise." {
		t.Fatalf("locked projection did not round trip: %#v", loaded)
	}
}
