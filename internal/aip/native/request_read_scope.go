package native

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"reasonix/internal/aip/contract"
)

var explicitEvidencePathPattern = regexp.MustCompile(`(?i)(?:[\p{L}\p{N}_.-]+[\\/])*[\p{L}\p{N}_.-]+\.(?:go|py|js|jsx|ts|tsx|java|rs|c|h|cc|cpp|hpp|cs|rb|php|swift|kt|kts|scala|sh|ps1|bat|cmd|html|css|scss|json|ya?ml|toml|xml|md|txt|sql|proto)`)

var explicitReadMarkers = []string{
	"only read",
	"must only read",
	"read only these",
	"\u53ea\u5141\u8bb8\u8bfb\u53d6",
	"\u4ec5\u5141\u8bb8\u8bfb\u53d6",
	"\u53ea\u53ef\u8bfb\u53d6",
	"\u4ec5\u53ef\u8bfb\u53d6",
	"\u53ea\u80fd\u8bfb\u53d6",
}

// explicitReadPathsFromRequest recognizes a user's exact natural-language
// read allowlist before repository inspection. It only activates for explicit
// restriction language; ordinary file mentions still use semantic discovery.
func explicitReadPathsFromRequest(root, request string) ([]string, bool, error) {
	lower := strings.ToLower(request)
	start, markerLength := -1, 0
	for _, marker := range explicitReadMarkers {
		if index := strings.Index(lower, marker); index >= 0 && (start < 0 || index < start) {
			start, markerLength = index, len(marker)
		}
	}
	if start < 0 {
		return nil, false, nil
	}
	clause := request[start+markerLength:]
	if readMarkerDescribesResourceMode(clause) {
		return nil, false, nil
	}
	if end := strings.IndexAny(clause, ";\uff1b\u3002\uff0c\n\r"); end >= 0 {
		clause = clause[:end]
	}
	candidates := contract.NormalizeStrings(explicitEvidencePathPattern.FindAllString(clause, -1))
	if len(candidates) == 0 {
		return nil, true, errors.New("explicit read restriction did not name an exact supported file path")
	}
	if len(candidates) > 32 {
		return nil, true, errors.New("explicit read restriction exceeds 32 exact paths")
	}
	rootAbs, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || rootAbs == "" {
		return nil, true, errors.New("explicit read restriction has an invalid task root")
	}
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		path := filepath.ToSlash(filepath.Clean(candidate))
		if path == "." || filepath.IsAbs(candidate) || strings.HasPrefix(path, "../") || strings.ContainsAny(path, "*?[]{}:") {
			return nil, true, fmt.Errorf("explicit read path must be exact and task-relative: %q", candidate)
		}
		full := filepath.Join(rootAbs, filepath.FromSlash(path))
		rel, relErr := filepath.Rel(rootAbs, full)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, true, fmt.Errorf("explicit read path escapes the task root: %q", candidate)
		}
		info, statErr := os.Stat(full)
		if statErr != nil || info.IsDir() {
			return nil, true, fmt.Errorf("explicit read path is unavailable: %q", candidate)
		}
		paths = append(paths, path)
	}
	return contract.NormalizeStrings(paths), true, nil
}

func readMarkerDescribesResourceMode(clause string) bool {
	clause = strings.ToLower(strings.TrimSpace(clause))
	for _, continuation := range []string{"\u6216\u8fd0\u884c", "\u6216\u6267\u884c", "or run", "or execute"} {
		if strings.HasPrefix(clause, continuation) {
			return true
		}
	}
	return false
}
