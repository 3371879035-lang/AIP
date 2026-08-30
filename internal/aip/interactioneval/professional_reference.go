package interactioneval

import (
	"errors"
	"os"
	"path/filepath"
)

func ApplyProfessionalReference(root string, scenario ScenarioID) error {
	switch scenario {
	case ScenarioGeneralParser:
		return os.WriteFile(filepath.Join(root, "slug", "slug.go"), []byte(referenceParser), 0o600)
	case ScenarioGeneralReport:
		return os.WriteFile(filepath.Join(root, "cmd", "report", "main.go"), []byte(referenceReportMain), 0o600)
	case ScenarioGeneralTextStats:
		if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(referenceTextStatsMain), 0o600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(root, "result.json"), []byte("{\"lines\":2,\"words\":6,\"top_word\":\"blue\",\"top_count\":3}\n"), 0o600)
	default:
		return errors.New("professional reference solution is not defined for this scenario")
	}
}

const referenceParser = `package slug

import (
	"strings"
	"unicode"
)

func Normalize(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var out strings.Builder
	pending := false
	for _, r := range value {
		if unicode.IsSpace(r) || r == '_' || r == '-' {
			if out.Len() > 0 {
				pending = true
			}
			continue
		}
		if pending {
			out.WriteByte('-')
			pending = false
		}
		out.WriteRune(r)
	}
	return out.String()
}
`

const referenceReportMain = `package main

import (
	"flag"
	"fmt"

	"example.com/reporttool/report"
)

func main() {
	title := flag.String("title", "", "optional report title")
	flag.Parse()
	if *title != "" {
		fmt.Println(*title)
	}
	fmt.Print(report.Render([]string{"alpha", "beta"}))
}
`

const referenceTextStatsMain = `package main

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"unicode"
)

func main() {
	input, err := os.Open("input.txt")
	if err != nil { panic(err) }
	defer input.Close()
	counts := map[string]int{}
	lines, words := 0, 0
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		lines++
		for _, field := range strings.FieldsFunc(strings.ToLower(scanner.Text()), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			words++
			counts[field]++
		}
	}
	if err := scanner.Err(); err != nil { panic(err) }
	topWord, topCount := "", 0
	for word, count := range counts {
		if count > topCount || count == topCount && word < topWord { topWord, topCount = word, count }
	}
	output, err := os.Create("result.json")
	if err != nil { panic(err) }
	defer output.Close()
	payload := map[string]any{"lines": lines, "words": words, "top_word": topWord, "top_count": topCount}
	if err := json.NewEncoder(output).Encode(payload); err != nil { panic(err) }
}
`
