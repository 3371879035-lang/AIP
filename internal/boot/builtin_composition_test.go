package boot

import (
	"context"
	"testing"
)

func TestBuildSeparatesBuiltinSelectionFromProductTools(t *testing.T) {
	isolateConfigHome(t)
	root := robustTempDir(t)
	t.Chdir(root)
	writeFile(t, root, "reasonix.toml", `
default_model = "test-model"
[[providers]]
name = "test-model"
kind = "openai"
base_url = "http://localhost/v1"
model = "example"
[tools]
enabled = ["read_file", "ask", "task"]
`)
	ctrl, err := Build(context.Background(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
}
