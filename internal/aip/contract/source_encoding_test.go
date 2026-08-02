package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAIPProductionSourcesAreUTF8WithoutKnownMojibake(t *testing.T) {
	_, current, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate AIP source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(current), "..", ".."))
	badFragments := []string{
		string([]rune{0x951b, 0xff1b}),
		string([]rune{0x93ba, 0xff1f}),
		string([]rune{0x6d60, 0x64b3}),
		string([]rune{utf8.RuneError}),
	}
	for _, rel := range []string{"aip", "aipcli"} {
		dir := filepath.Join(root, rel)
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !utf8.Valid(raw) {
				t.Errorf("%s is not valid UTF-8", path)
				return nil
			}
			text := string(raw)
			for _, fragment := range badFragments {
				if strings.Contains(text, fragment) {
					t.Errorf("%s contains mojibake fragment %q", path, fragment)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
