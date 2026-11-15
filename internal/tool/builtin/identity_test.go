package builtin

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
)

func TestIdentityBindingPreservesToolContracts(t *testing.T) {
	root := t.TempDir()
	plain := Workspace{Dir: root}.Tools()
	bound := Workspace{Dir: root, Bash: sandbox.Spec{AccessToken: 1}}.Tools()
	if len(plain) != len(bound) {
		t.Fatal("identity selection changed the available tool set")
	}
	for n, before := range plain {
		after := bound[n]
		if before.Name() != after.Name() || before.Description() != after.Description() || before.ReadOnly() != after.ReadOnly() || !reflect.DeepEqual(before.Schema(), after.Schema()) {
			t.Fatalf("identity binding changed model-facing tool contract: %s", before.Name())
		}
		_, hadPreview := before.(tool.Previewer)
		_, hasPreview := after.(tool.Previewer)
		if hadPreview != hasPreview {
			t.Fatalf("identity binding lost approval preview: %s", before.Name())
		}
		beforeHint, hadHint := before.(tool.SnipHinter)
		afterHint, hasHint := after.(tool.SnipHinter)
		if hadHint != hasHint || hadHint && beforeHint.SnipHint() != afterHint.SnipHint() {
			t.Fatalf("identity binding changed output geometry: %s", before.Name())
		}
	}
	encoded, err := json.Marshal(sandbox.Spec{AccessToken: 12345, Mode: "off"})
	if err != nil || strings.Contains(string(encoded), "12345") || strings.Contains(string(encoded), "AccessToken") {
		t.Fatal("borrowed execution handle entered a serialized configuration")
	}
}
