package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestAuthorityEnvelopeLetsL2ChooseExactFilesInsideDirectoryAuthorization(t *testing.T) {
	root := t.TempDir()
	for relative, content := range map[string]string{
		"README.md":                       "platform\n",
		"src/app.py":                      "def existing():\n    return 1\n",
		"archive/old.py":                  "do_not_read = True\n",
		"experiments/previous/train.py":   "old_experiment = True\n",
		"experiments/previous/checkpoint": "opaque-checkpoint\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	envelope, err := authorityEnvelopeFromRequest(root, "From zero, create an experiment under experiments/memory_run/. Do not read archive.")
	if err != nil {
		t.Fatal(err)
	}
	if !authorityAllowsPath(envelope, "experiments/memory_run/train.py", envelope.CreateRoots) {
		t.Fatal("new experiment path was not authorized")
	}
	if authorityAllowsPath(envelope, "archive/old.py", envelope.ReadRoots) {
		t.Fatal("denied archive path was authorized")
	}
	if authorityAllowsPath(envelope, "experiments/previous/train.py", envelope.ReadRoots) {
		t.Fatal("old experiment path was authorized")
	}
	for _, denied := range envelope.DeniedRoots {
		if strings.Contains(denied, "previous") {
			t.Fatalf("old experiment name leaked into authority envelope: %#v", envelope.DeniedRoots)
		}
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, authorityMetadataDeniedRoots(envelope))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range metadata.Snapshot.Files {
		if file.Path == "archive/old.py" || strings.HasPrefix(file.Path, "experiments/") {
			t.Fatal("denied source entered metadata inspection")
		}
	}
	discovery, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"README.md", "src/app.py"}, CreatePaths: []string{"experiments/memory_run/train.py"},
		VerificationCommands: []string{"python -m unittest discover -s experiments/memory_run"}, Reason: "new experiment needs the documented platform entry point",
	}, metadata)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Candidate.CreatePaths) != 1 || discovery.Candidate.CreatePaths[0] != "experiments/memory_run/train.py" {
		t.Fatalf("candidate = %#v", discovery.Candidate)
	}
	if len(discovery.Commands) != 1 || discovery.Commands[0].ID != "method-verify-01" {
		t.Fatalf("commands = %#v", discovery.Commands)
	}
}

func TestMethodScopeRejectsDeniedAndOutOfRootPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.py"), []byte("pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "archive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "archive", "old.py"), []byte("pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope, err := authorityEnvelopeFromRequest(root, "Create a new experiment under experiments/new_run/ from scratch")
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := aipruntime.InspectProjectMetadata(root, envelope.DeniedRoots)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"archive/old.py"}, CreatePaths: []string{"experiments/new_run/main.py"},
		VerificationCommands: []string{"python -m unittest"}, Reason: "bad read",
	}, metadata); err == nil {
		t.Fatal("denied archive read was accepted")
	}
	if _, err := discoveryFromMethodScope(root, envelope, contract.MethodScopeProposal{
		ReadPaths: []string{"app.py"}, CreatePaths: []string{"src/main.py"},
		VerificationCommands: []string{"python -m unittest"}, Reason: "bad create root",
	}, metadata); err == nil {
		t.Fatal("out-of-root create was accepted")
	}
}

func TestMethodScopeAllowsPinnedPythonMinorVersion(t *testing.T) {
	commands, err := methodScopeCommands(contract.MethodScopeProposal{
		VerificationCommands: []string{"python3.8 -m compileall experiments/new_run"},
		Reason:               "compile the new experiment",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 1 || commands[0].Command != "python3.8 -m compileall experiments/new_run" {
		t.Fatalf("commands = %#v", commands)
	}
}
