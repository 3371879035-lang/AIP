package e2e_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var forbiddenProductDependencies = []string{
	"reasonix/internal/control",
	"reasonix/internal/recovery",
	"reasonix/internal/cli",
	"reasonix/internal/serve",
	"reasonix/internal/bot",
	"reasonix/internal/remote/workbench/runtime",
	"reasonix/desktop",
	"reasonix/internal/aip/execution/reasonix",
}

func TestScenarioH_CleanCompositionExcludesOldProductLifecycle(t *testing.T) {
	root := moduleRoot(t)
	assertGoListHasNoForbiddenDependencies(t, root, "-deps", "./cmd/aip")
	assertGoListHasNoForbiddenDependencies(t, root, "-deps", "./internal/aip/app")
	assertGoListHasNoForbiddenDependencies(t, root, "-deps", "./internal/aip/...")
	assertPathAbsent(t, root, "internal/aip/execution/reasonix")
	assertExecutionHasNoWholeRuntimeType(t, root)
	for _, path := range []string{"internal/aip/adapter", "internal/aip/native", "internal/aip/graph"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); err == nil {
			t.Fatalf("legacy AIP lifecycle directory exists: %s", path)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestLocalProductEntriesExcludeLegacyProductOwners(t *testing.T) {
	root := moduleRoot(t)
	assertGoListHasNoForbiddenDependencies(t, root, "-deps", "./cmd/aip")
	assertNestedGoListHasNoForbiddenDependencies(t, filepath.Join(root, "desktop"), "./cmd/aip-desktop")

	buildScript, err := os.ReadFile(filepath.Join(root, "scripts", "build-aip-windows.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"cmd\\reasonix", "reasonix-desktop", "desktop\\main.go"} {
		if bytes.Contains(bytes.ToLower(buildScript), bytes.ToLower([]byte(forbidden))) {
			t.Errorf("AIP production build retains legacy entry %q", forbidden)
		}
	}
	if !bytes.Contains(buildScript, []byte("bin/aip.exe")) && !bytes.Contains(buildScript, []byte("bin\\aip.exe")) {
		t.Error("AIP build does not isolate the case-colliding Windows CLI path")
	}
}

func assertNestedGoListHasNoForbiddenDependencies(t *testing.T, directory, target string) {
	t.Helper()
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	command := exec.Command(goTool, "list", "-deps", target)
	command.Dir = directory
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", target, err, output)
	}
	for _, dependency := range strings.Fields(string(output)) {
		for _, forbidden := range forbiddenProductDependencies {
			if forbiddenDependency(dependency, forbidden) {
				t.Fatalf("%s depends on forbidden old product package %s", target, dependency)
			}
		}
	}
}

func assertPathAbsent(t *testing.T, root, path string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if _, err := os.Stat(full); err == nil {
		t.Fatalf("obsolete production path exists: %s", path)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func assertExecutionHasNoWholeRuntimeType(t *testing.T, root string) {
	t.Helper()
	directory := filepath.Join(root, "internal", "aip", "execution")
	packages, err := parser.ParseDir(token.NewFileSet(), directory, func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range packages {
		for _, file := range pkg.Files {
			for _, declaration := range file.Decls {
				generic, ok := declaration.(*ast.GenDecl)
				if !ok || generic.Tok != token.TYPE {
					continue
				}
				for _, spec := range generic.Specs {
					typeSpec, ok := spec.(*ast.TypeSpec)
					if ok && typeSpec.Name.Name == "Runtime" {
						t.Fatal("execution package still declares a whole Runtime type")
					}
				}
			}
		}
	}
}

func assertGoListHasNoForbiddenDependencies(t *testing.T, root string, arguments ...string) {
	t.Helper()
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	command := exec.Command(goTool, append([]string{"list", "-json"}, arguments...)...)
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list %v: %v\n%s", arguments, err, exit.Stderr)
		}
		t.Fatalf("go list %v: %v", arguments, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(output))
	for decoder.More() {
		var pkg struct {
			ImportPath string
			Imports    []string
		}
		if err := decoder.Decode(&pkg); err != nil {
			t.Fatal(err)
		}
		for _, dependency := range append([]string{pkg.ImportPath}, pkg.Imports...) {
			for _, forbidden := range forbiddenProductDependencies {
				if forbiddenDependency(dependency, forbidden) {
					t.Fatalf("%s depends on forbidden old product package %s", pkg.ImportPath, dependency)
				}
			}
		}
	}
}

func forbiddenDependency(dependency, forbidden string) bool {
	if dependency == forbidden {
		return true
	}
	// The clean Desktop command lives in the nested reasonix/desktop module;
	// only its retired root package is a legacy product owner.
	return forbidden != "reasonix/desktop" && strings.HasPrefix(dependency, forbidden+"/")
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate dependency test")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}
