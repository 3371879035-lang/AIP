package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAIPSourcesAreUTF8WithoutKnownMojibake(t *testing.T) {
	_, current, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate AIP source tree")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(current), "..", ".."))
	badFragments := []string{
		"闇" + "€姹",
		"缂" + "栫▼",
		"淇" + "",
		"姝" + "ヨ繘",
		"锛" + "氭",
		"銆" + "備",
		"楠" + "屾敹",
		"淇" + "濈暀",
		"鎺" + "ュ彈",
		string([]rune{utf8.RuneError}),
	}
	for _, rel := range []string{"aip", "aipcli"} {
		dir := filepath.Join(root, rel)
		err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || filepath.Ext(path) != ".go" {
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
