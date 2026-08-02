package contract

import (
	"strings"
	"testing"
)

func TestCanonicalJSONSortsObjectKeysAndPreservesArrayOrder(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{
		"z": []any{"second", "first"},
		"a": map[string]any{"b": 2, "a": "<ok>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a":{"a":"<ok>","b":2},"z":["second","first"]}`
	if string(got) != want {
		t.Fatalf("canonical JSON = %s, want %s", got, want)
	}
}

func TestNormalizeBriefMakesEquivalentInputHashEqual(t *testing.T) {
	a := NormalizeBrief(IdeaBrief{ID: " x ", Requirements: []string{"b", "a", "a"}, Unknowns: []string{" z "}})
	b := NormalizeBrief(IdeaBrief{ID: "x", Requirements: []string{"a", "b"}, Unknowns: []string{"z"}})
	ha, err := SHA256(a)
	if err != nil {
		t.Fatal(err)
	}
	hb, err := SHA256(b)
	if err != nil {
		t.Fatal(err)
	}
	if ha != hb || len(ha) != 64 || strings.Trim(ha, "0123456789abcdef") != "" {
		t.Fatalf("hashes differ or are invalid: %q %q", ha, hb)
	}
}
