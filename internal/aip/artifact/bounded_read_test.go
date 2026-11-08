package artifact

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/work"
)

func TestBoundedInputReadersPreserveTextSemantics(t *testing.T) {
	for _, test := range []struct {
		name, content, want string
		limit               int
		truncated, binary   bool
	}{
		{name: "empty", limit: 4},
		{name: "short", content: "abc", want: "abc", limit: 4},
		{name: "exact", content: "abcd", want: "abcd", limit: 4},
		{name: "long", content: "abcde", want: "abcd", limit: 4, truncated: true},
		{name: "utf8-boundary", content: "ab\u4e2dZ", want: "ab", limit: 4, truncated: true},
		{name: "utf8-complete", content: "a\u4e2dZ", want: "a\u4e2d", limit: 4, truncated: true},
		{name: "invalid-utf8", content: "a\xffb", want: "a\ufffdb", limit: 4},
		{name: "binary", content: "a\x00b", limit: 4, binary: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := registeredReaderInput(t, test.content)
			prefix, err := readCurrentPrefix(input, int64(test.limit))
			if err != nil || !bytes.Equal(prefix, []byte(test.content)[:min(len(test.content), test.limit)]) {
				t.Fatalf("prefix=%q err=%v", prefix, err)
			}
			text, truncated, err := readCurrentText(input, test.limit)
			if test.binary {
				if err == nil || !strings.Contains(err.Error(), "binary") || text != "" {
					t.Fatalf("binary input: text=%q err=%v", text, err)
				}
				return
			}
			if err != nil || text != test.want || truncated != test.truncated {
				t.Fatalf("text=%q truncated=%v err=%v; want=%q truncated=%v", text, truncated, err, test.want, test.truncated)
			}
		})
	}
}

func TestBoundedInputReadersRejectChangedUnreadTail(t *testing.T) {
	input := registeredReaderInput(t, "head-original")
	if err := os.WriteFile(input.Path, []byte("head-modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	if raw, err := readCurrentPrefix(input, 4); err == nil || len(raw) != 0 {
		t.Fatalf("prefix accepted changed tail: %q %v", raw, err)
	}
	if text, _, err := readCurrentText(input, 4); err == nil || text != "" {
		t.Fatalf("text accepted changed tail: %q %v", text, err)
	}
}

func registeredReaderInput(t *testing.T, content string) work.InputArtifact {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path, MediaType: "text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	return inputs[0]
}
