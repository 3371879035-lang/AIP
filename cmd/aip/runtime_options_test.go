package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProductModelOptionsUseLoadedWorkspaceSnapshotByDefault(t *testing.T) {
	workspace := t.TempDir()
	configText := "default_model = 'local/example'\n[[providers]]\nname = 'local'\nkind = 'openai'\nbase_url = 'http://127.0.0.1:1/v1'\nmodel = 'example'\n"
	if err := os.WriteFile(filepath.Join(workspace, "reasonix.toml"), []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}

	options, err := productModelOptions(workspace, "")
	if err != nil {
		t.Fatal(err)
	}
	if options.Config == nil || options.ConfigPath != "" {
		t.Fatalf("default options = %+v, want loaded snapshot only", options)
	}
	if options.Config.DefaultModel != "local/example" {
		t.Fatalf("default model = %q", options.Config.DefaultModel)
	}
}

func TestProductModelOptionsKeepExplicitConfigIsolated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "explicit.toml")
	options, err := productModelOptions(t.TempDir(), path)
	if err != nil {
		t.Fatal(err)
	}
	if options.Config != nil || options.ConfigPath != path {
		t.Fatalf("explicit options = %+v", options)
	}
}
