package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestObservationSchemaAndPriorArtAreValidJSON(t *testing.T) {
	root := filepath.Join("..", "..", "..", "aip")
	for _, relative := range []string{
		filepath.Join("spec", "contracts.v1.2.schema.json"),
		filepath.Join("spec", "contracts.v1.3.schema.json"),
		"toolchains.v1.2.json",
		filepath.Join("prior-art", "runtime-observer.v1.2.json"),
		filepath.Join("prior-art", "semantic-runtime.v1.3.json"),
	} {
		data, err := os.ReadFile(filepath.Join(root, relative))
		if err != nil {
			t.Fatalf("read %s: %v", relative, err)
		}
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatalf("parse %s: %v", relative, err)
		}
	}
}
