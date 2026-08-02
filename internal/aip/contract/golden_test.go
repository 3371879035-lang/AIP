package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanonicalGolden(t *testing.T) {
	base := filepath.Join("..", "..", "..", "aip", "testdata")
	for _, version := range []string{"v0.6", "v0.8"} {
		t.Run(version, func(t *testing.T) {
			input, err := os.ReadFile(filepath.Join(base, "canonical-"+version+".input.json"))
			if err != nil {
				t.Fatal(err)
			}
			var value any
			dec := json.NewDecoder(strings.NewReader(string(input)))
			dec.UseNumber()
			if err := dec.Decode(&value); err != nil {
				t.Fatal(err)
			}
			got, err := CanonicalJSON(value)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join(base, "canonical-"+version+".expected.json"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != strings.TrimSpace(string(want)) {
				t.Fatalf("canonical golden mismatch\ngot:  %s\nwant: %s", got, want)
			}
			wantHash, err := os.ReadFile(filepath.Join(base, "canonical-"+version+".sha256"))
			if err != nil {
				t.Fatal(err)
			}
			gotHash, err := SHA256(value)
			if err != nil {
				t.Fatal(err)
			}
			if gotHash != strings.TrimSpace(string(wantHash)) {
				t.Fatalf("golden hash = %s, want %s", gotHash, wantHash)
			}
		})
	}
}
