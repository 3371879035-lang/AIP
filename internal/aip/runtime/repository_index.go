package runtime

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/tool/builtin"
)

type RepositorySymbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Parent    string `json:"parent,omitempty"`
	Signature string `json:"signature,omitempty"`
}

type RepositoryIndex struct {
	Version       string              `json:"version"`
	Files         []string            `json:"files"`
	Symbols       []RepositorySymbol  `json:"symbols"`
	TestFiles     []string            `json:"test_files"`
	AdjacentTests map[string][]string `json:"adjacent_tests"`
	SHA256        string              `json:"sha256"`
}

func BuildRepositoryIndex(ctx context.Context, root string) (RepositoryIndex, error) {
	files, err := projectFiles(root)
	if err != nil {
		return RepositoryIndex{}, err
	}
	symbols, err := builtin.CollectIndexSymbols(ctx, root)
	if err != nil {
		return RepositoryIndex{}, err
	}
	index := RepositoryIndex{Version: "aip.repository-index/v1", Files: files, AdjacentTests: map[string][]string{}}
	for _, item := range symbols {
		index.Symbols = append(index.Symbols, RepositorySymbol(item))
	}
	for _, path := range files {
		if isTestPath(path) {
			index.TestFiles = append(index.TestFiles, path)
		}
	}
	for _, source := range files {
		if isTestPath(source) || !isIndexableSource(source) {
			continue
		}
		for _, test := range index.TestFiles {
			if adjacentTest(root, source, test) {
				index.AdjacentTests[source] = append(index.AdjacentTests[source], test)
			}
		}
	}
	sort.Strings(index.Files)
	sort.Strings(index.TestFiles)
	for path := range index.AdjacentTests {
		sort.Strings(index.AdjacentTests[path])
	}
	hashView := index
	hashView.SHA256 = ""
	index.SHA256, err = contract.SHA256(hashView)
	return index, err
}

// BuildRepositoryIndexForPaths deliberately avoids repository discovery and
// source parsing. Exact bootstrap contracts already name their only permitted
// references, so a broader index would violate their read authority.
func BuildRepositoryIndexForPaths(paths []string) (RepositoryIndex, error) {
	index := RepositoryIndex{Version: "aip.repository-index/v1", Files: contract.NormalizeStrings(paths), AdjacentTests: map[string][]string{}}
	for _, path := range index.Files {
		if isTestPath(path) {
			index.TestFiles = append(index.TestFiles, path)
		}
	}
	var err error
	index.SHA256, err = contract.SHA256(index)
	return index, err
}

func isTestPath(path string) bool {
	clean := strings.ToLower(filepath.ToSlash(path))
	base := filepath.Base(clean)
	return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.go") ||
		strings.Contains(base, ".test.") || strings.Contains(clean, "/test/") ||
		strings.Contains(clean, "/tests/") || strings.HasPrefix(clean, "test/") || strings.HasPrefix(clean, "tests/")
}

func isIndexableSource(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go", ".py", ".js", ".jsx", ".ts", ".tsx", ".rs", ".java", ".kt", ".cs", ".c", ".cc", ".cpp", ".h", ".hpp":
		return true
	default:
		return false
	}
}

func adjacentTest(root, source, test string) bool {
	sourceStem := strings.TrimSuffix(strings.ToLower(filepath.Base(source)), strings.ToLower(filepath.Ext(source)))
	testStem := strings.TrimSuffix(strings.ToLower(filepath.Base(test)), strings.ToLower(filepath.Ext(test)))
	testStem = strings.TrimPrefix(testStem, "test_")
	testStem = strings.TrimSuffix(testStem, "_test")
	if sourceStem == testStem {
		return true
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(test)))
	if err == nil && strings.Contains(strings.ToLower(string(data)), sourceStem) {
		return true
	}
	return false
}
