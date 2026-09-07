package app

import (
	"context"
	"reflect"
	"testing"

	"reasonix/internal/agent/testutil"
)

func TestOptionsAcceptCapabilitiesNotWholeRuntime(t *testing.T) {
	typ := reflect.TypeOf(Options{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("Options still accepts a whole Runtime")
	}
	for _, name := range []string{"InteractionProvider", "ExecutionProvider"} {
		if _, ok := typ.FieldByName(name); !ok {
			t.Fatalf("Options is missing %s", name)
		}
	}
}

func TestComposeSuppliesProductionClockAndIDs(t *testing.T) {
	host, err := Compose(context.Background(), Options{
		InteractionProvider: testutil.NewMock("interaction"),
		ExecutionProvider:   testutil.NewMock("execution"),
		StateRoot:           t.TempDir(),
		CandidateRoot:       t.TempDir(),
	})
	if err != nil || host == nil {
		t.Fatalf("Compose = %v, %v", host, err)
	}
}

func TestRandomIDsAreKindedAndDistinct(t *testing.T) {
	ids := randomIDs{}
	first, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	second, err := ids.Next("turn")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) != len("turn-")+32 || first[:5] != "turn-" {
		t.Fatalf("unexpected IDs %q %q", first, second)
	}
}
