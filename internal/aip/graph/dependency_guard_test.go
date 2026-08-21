package graph

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestGraphPackageDoesNotDependOnHigherRuntimeLayers(t *testing.T) {
	_, current, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate graph package")
	}
	root := filepath.Dir(current)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range file.Imports {
			value, err := strconv.Unquote(imported.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"reasonix/internal/aip/runtime", "reasonix/internal/aip/native", "reasonix/internal/aip/adapter"} {
				if value == forbidden || strings.HasPrefix(value, forbidden+"/") {
					t.Fatalf("graph authority imports higher layer %q in %s", value, entry.Name())
				}
			}
		}
	}
}
