package diagnosis

import (
	"strings"
	"testing"
)

func TestCountDiff(t *testing.T) {
	for _, test := range []struct {
		name, text     string
		added, deleted int
		created        bool
	}{
		{"empty", "", 0, 0, false},
		{"headers", "--- a/file\n+++ b/file\n@@ -1 +1 @@\n-old\n+new\n context\n", 1, 1, false},
		{"no-final-newline", "-old\n+new", 1, 1, false},
		{"crlf", "--- a/file\r\n+++ b/file\r\n-old\r\n+new\r\n", 1, 1, false},
		{"blank-lines", "\n+\n-\n\n", 1, 1, false},
		{"new-mode", "new file mode 100644\n+++ b/file\n+new\n", 1, 0, true},
		{"dev-null", "--- /dev/null\n+++ b/file\n+new", 1, 0, true},
		{"binary", "Binary files a/file and b/file differ\n", 0, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			added, deleted, created := countDiff(test.text)
			if added != test.added || deleted != test.deleted || created != test.created {
				t.Fatalf("got (%d, %d, %t), want (%d, %d, %t)", added, deleted, created, test.added, test.deleted, test.created)
			}
		})
	}
}

func BenchmarkCountDiff(b *testing.B) {
	text := "--- a/file\n+++ b/file\n" + strings.Repeat("-old\n+new\n context\n", 10000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		added, deleted, created := countDiff(text)
		if added != 10000 || deleted != 10000 || created {
			b.Fatal("incorrect diff metrics")
		}
	}
}
