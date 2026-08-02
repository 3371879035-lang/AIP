package runtime

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var unifiedHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+\d+(?:,\d+)? @@`)

// normalizeReplacementPadding removes one shared presentation space from a
// replacement block only when every removed line then matches the real source
// exactly. It never guesses indentation for an addition-only block.
func normalizeReplacementPadding(root string, patch []byte) ([]byte, bool, error) {
	text := strings.ReplaceAll(string(patch), "\r\n", "\n")
	hasFinalNewline := strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	changed := false
	var sourceLines []string
	oldLine := 0
	inHunk := false

	for index := 0; index < len(lines); {
		line := lines[index]
		if strings.HasPrefix(line, "--- ") {
			path := strings.TrimSpace(strings.TrimPrefix(line, "--- "))
			path = strings.Split(path, "\t")[0]
			path = strings.TrimPrefix(path, "a/")
			if path == "/dev/null" {
				sourceLines = nil
				index++
				continue
			}
			clean, err := normalizeDeliveryPath(path)
			if err != nil {
				return nil, false, err
			}
			full, err := resolveInside(root, clean)
			if err != nil {
				return nil, false, err
			}
			content, err := os.ReadFile(full)
			if err != nil {
				return nil, false, fmt.Errorf("read patch source %q: %w", clean, err)
			}
			sourceLines = strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
			inHunk = false
			index++
			continue
		}
		if match := unifiedHunkHeader.FindStringSubmatch(line); match != nil {
			start, err := strconv.Atoi(match[1])
			if err != nil || start < 1 {
				return nil, false, fmt.Errorf("invalid unified diff hunk header %q", line)
			}
			oldLine = start - 1
			inHunk = true
			index++
			continue
		}
		if !inHunk {
			index++
			continue
		}
		if strings.HasPrefix(line, " ") {
			oldLine++
			index++
			continue
		}
		if strings.HasPrefix(line, "\\") {
			index++
			continue
		}
		if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") {
			inHunk = false
			index++
			continue
		}

		start := index
		sourceIndex := oldLine
		removed := []struct {
			lineIndex   int
			sourceIndex int
		}{}
		added := []int{}
		for index < len(lines) && (strings.HasPrefix(lines[index], "+") || strings.HasPrefix(lines[index], "-")) {
			if strings.HasPrefix(lines[index], "-") {
				removed = append(removed, struct {
					lineIndex   int
					sourceIndex int
				}{index, sourceIndex})
				sourceIndex++
			} else {
				added = append(added, index)
			}
			index++
		}
		oldLine = sourceIndex
		canNormalize := len(removed) > 0 && len(added) > 0 && sourceLines != nil
		for _, item := range removed {
			content := strings.TrimPrefix(lines[item.lineIndex], "-")
			if !strings.HasPrefix(content, " ") || item.sourceIndex >= len(sourceLines) || sourceLines[item.sourceIndex] != strings.TrimPrefix(content, " ") {
				canNormalize = false
				break
			}
		}
		if canNormalize {
			for _, lineIndex := range added {
				if !strings.HasPrefix(strings.TrimPrefix(lines[lineIndex], "+"), " ") {
					canNormalize = false
					break
				}
			}
		}
		if canNormalize {
			for lineIndex := start; lineIndex < index; lineIndex++ {
				lines[lineIndex] = lines[lineIndex][:1] + lines[lineIndex][2:]
			}
			changed = true
			continue
		}
		for _, item := range removed {
			if item.sourceIndex >= len(sourceLines) {
				continue
			}
			candidate := strings.TrimPrefix(lines[item.lineIndex], "-")
			actual := sourceLines[item.sourceIndex]
			if candidate != actual && equivalentTripleQuotedLine(candidate, actual) {
				lines[item.lineIndex] = "-" + actual
				changed = true
			}
		}
	}

	result := strings.Join(lines, "\n")
	if hasFinalNewline {
		result += "\n"
	}
	return []byte(result), changed, nil
}

func equivalentTripleQuotedLine(left, right string) bool {
	leftValue, leftOK := tripleQuotedValue(left)
	rightValue, rightOK := tripleQuotedValue(right)
	return leftOK && rightOK && leftValue == rightValue
}

func tripleQuotedValue(value string) (string, bool) {
	value = strings.TrimSpace(value)
	for _, delimiter := range []string{`"""`, `'''`} {
		if strings.HasPrefix(value, delimiter) && strings.HasSuffix(value, delimiter) && len(value) >= len(delimiter)*2 {
			return strings.TrimSuffix(strings.TrimPrefix(value, delimiter), delimiter), true
		}
	}
	return "", false
}
