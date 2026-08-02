package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeReplacementPaddingUsesExactSourceEvidence(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "test_file_advisor.py")
	source := "\"\"\"Baseline.\"\"\"\n\nimport unittest\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := []byte("--- a/test_file_advisor.py\n+++ b/test_file_advisor.py\n@@ -1,3 +1,3 @@\n- \"\"\"Baseline.\"\"\"\n+ \"\"\"Behavior tests.\"\"\"\n \n import unittest\n")

	normalized, changed, err := normalizeReplacementPadding(root, patch)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !strings.Contains(string(normalized), "-\"\"\"Baseline.\"\"\"\n+\"\"\"Behavior tests.\"\"\"") {
		t.Fatalf("presentation padding was not normalized:\n%s", normalized)
	}
	if err := applyPatchAt(root, normalized); err != nil {
		t.Fatalf("normalized patch did not apply: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(content), "\"\"\"Behavior tests.\"\"\"") {
		t.Fatalf("normalized replacement changed code indentation incorrectly: %q", content)
	}
}

func TestNormalizeReplacementPaddingPreservesRealIndentation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "module.py")
	if err := os.WriteFile(path, []byte("if ready:\n    run()\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := []byte("--- a/module.py\n+++ b/module.py\n@@ -1,2 +1,2 @@\n if ready:\n-    run()\n+    verify()\n")

	normalized, changed, err := normalizeReplacementPadding(root, patch)
	if err != nil {
		t.Fatal(err)
	}
	if changed || string(normalized) != string(patch) {
		t.Fatalf("real indentation was rewritten:\n%s", normalized)
	}
}

func TestNormalizeDeletionQuoteDelimiterUsesExactSourceLine(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "test_file_advisor.py")
	source := "\"\"\"Baseline proves only importability.\"\"\"\n\nimport unittest\n"
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := []byte("--- a/test_file_advisor.py\n+++ b/test_file_advisor.py\n@@ -1,3 +1,3 @@\n-'''Baseline proves only importability.'''\n+\"\"\"Behavior tests.\"\"\"\n \n import unittest\n")

	normalized, changed, err := normalizeReplacementPadding(root, patch)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || !strings.Contains(string(normalized), "-\"\"\"Baseline proves only importability.\"\"\"") {
		t.Fatalf("quoted deletion was not grounded in the exact source:\n%s", normalized)
	}
	if err := applyPatchAt(root, normalized); err != nil {
		t.Fatalf("grounded patch did not apply: %v", err)
	}
}
