package tool

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeArgumentsPreservesNumbersAndRejectsDuplicateMembers(t *testing.T) {
	arguments, err := DecodeArguments(json.RawMessage(`{"account_id":9007199254740993,"nested":{"amount":9007199254740995}}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"9007199254740993", "9007199254740995"} {
		if !strings.Contains(string(encoded), value) {
			t.Fatalf("decoded arguments changed %s: %s", value, encoded)
		}
	}
	for _, raw := range []string{
		`{"account_id":"dangerous","account_id":"safe"}`,
		`{"nested":{"account_id":"dangerous","account_id":"safe"}}`,
	} {
		if _, err := DecodeArguments(json.RawMessage(raw)); err == nil || !strings.Contains(err.Error(), "duplicate JSON object member") {
			t.Fatalf("duplicate arguments %s were accepted: %v", raw, err)
		}
	}
}
