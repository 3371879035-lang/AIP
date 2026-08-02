// Package smokefixture defines the three bounded Python tasks used to prove
// that the native graph runtime can schedule a complete AIP code loop.
package smokefixture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

type Descriptor struct {
	CaseID             string
	Request            string
	ImplementationPath string
	OriginalSource     string
	CorrectedSource    string
	VerificationMode   string
	Files              map[string]string
}

func Definition(caseID string) (Descriptor, error) {
	descriptor, ok := definitions[caseID]
	if !ok {
		return Descriptor{}, fmt.Errorf("unknown smoke case %q", caseID)
	}
	descriptor.Files = cloneFiles(descriptor.Files)
	return descriptor, nil
}

func Write(root, caseID string) (Descriptor, error) {
	descriptor, err := Definition(caseID)
	if err != nil {
		return Descriptor{}, err
	}
	root, err = filepath.Abs(root)
	if err != nil || root == "" {
		return Descriptor{}, errors.New("smoke fixture requires an absolute root")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Descriptor{}, err
	}
	paths := make([]string, 0, len(descriptor.Files))
	for path := range descriptor.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, relative := range paths {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return Descriptor{}, err
		}
		if err := os.WriteFile(target, []byte(descriptor.Files[relative]), 0o600); err != nil {
			return Descriptor{}, err
		}
	}
	return descriptor, nil
}

func cloneFiles(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for path, body := range values {
		cloned[path] = body
	}
	return cloned
}

var definitions = map[string]Descriptor{
	"004": {
		CaseID:             "004",
		Request:            "Update normalize_label in string_tools.py so labels are lowercase and hyphen-separated. Punctuation, underscores, whitespace, repeated separators, and edge separators must normalize consistently. Empty or separator-only input must return an empty string. Keep the change minimal, preserve normalize_label, change only string_tools.py, and do not add dependencies.",
		ImplementationPath: "string_tools.py",
		OriginalSource:     "def normalize_label(value: str) -> str:\n    \"\"\"Return a stable label for filenames and benchmark ids.\"\"\"\n    return \"-\".join(value.lower().split())\n",
		CorrectedSource:    "import re\n\n\ndef normalize_label(value: str) -> str:\n    \"\"\"Return a stable label for filenames and benchmark ids.\"\"\"\n    normalized = re.sub(r\"[^a-z0-9]+\", \"-\", value.lower())\n    return normalized.strip(\"-\")\n",
		VerificationMode:   "existing_failure",
		Files: map[string]string{
			"string_tools.py":      "def normalize_label(value: str) -> str:\n    \"\"\"Return a stable label for filenames and benchmark ids.\"\"\"\n    return \"-\".join(value.lower().split())\n",
			"test_string_tools.py": "import unittest\n\nfrom string_tools import normalize_label\n\n\nclass NormalizeLabelTests(unittest.TestCase):\n    def test_punctuation(self):\n        self.assertEqual(normalize_label(\"  AI_Programming: Prototype!  \"), \"ai-programming-prototype\")\n\n    def test_repeated(self):\n        self.assertEqual(normalize_label(\"Reasonix---Lab   v0.1\"), \"reasonix-lab-v0-1\")\n\n    def test_edges(self):\n        self.assertEqual(normalize_label(\"!!!Reasonix Lab???\"), \"reasonix-lab\")\n        self.assertEqual(normalize_label(\"___!!!___\"), \"\")\n",
			".aip/verify.json":     "{\"version\":\"aip.verify/v1\",\"id\":\"python-unittest\",\"command\":\"python -B -m unittest discover -s . -p test_*.py -v\",\"timeout_seconds\":120}\n",
		},
	},
	"005": {
		CaseID:             "005",
		Request:            "Fix parse_retry_after in retry_policy.py so it accepts integer seconds, values ending in s, and values ending in m where minutes are converted to seconds. Preserve the public function, change only retry_policy.py, and do not add dependencies.",
		ImplementationPath: "retry_policy.py",
		OriginalSource:     "def parse_retry_after(value: str) -> int:\n    return int(value)\n",
		CorrectedSource:    "def parse_retry_after(value: str) -> int:\n    if value.endswith(\"s\"):\n        return int(value[:-1])\n    if value.endswith(\"m\"):\n        return int(value[:-1]) * 60\n    return int(value)\n",
		VerificationMode:   "existing_failure",
		Files: map[string]string{
			"retry_policy.py":      "def parse_retry_after(value: str) -> int:\n    return int(value)\n",
			"test_retry_policy.py": "import unittest\n\nfrom retry_policy import parse_retry_after\n\n\nclass RetryPolicyTests(unittest.TestCase):\n    def test_seconds_suffix(self):\n        self.assertEqual(parse_retry_after(\"45s\"), 45)\n\n    def test_minutes_suffix(self):\n        self.assertEqual(parse_retry_after(\"2m\"), 120)\n\n    def test_plain_seconds(self):\n        self.assertEqual(parse_retry_after(\"30\"), 30)\n",
			".aip/verify.json":     "{\"version\":\"aip.verify/v1\",\"id\":\"python-unittest\",\"command\":\"python -B -m unittest discover -s . -p test_*.py -v\",\"timeout_seconds\":120}\n",
		},
	},
	"006": {
		CaseID:             "006",
		Request:            "Refactor status_label in status_label.py to be easier to read without changing its signature or behavior. Archived must take priority, done must map to complete, and all other statuses must map to active. Change only status_label.py, keep the diff minimal, and do not add dependencies.",
		ImplementationPath: "status_label.py",
		OriginalSource:     "def status_label(status: str, archived: bool) -> str:\n    if archived:\n        return \"archived\"\n    else:\n        if status == \"done\":\n            return \"complete\"\n        else:\n            return \"active\"\n",
		CorrectedSource:    "def status_label(status: str, archived: bool) -> str:\n    if archived:\n        return \"archived\"\n    if status == \"done\":\n        return \"complete\"\n    return \"active\"\n",
		VerificationMode:   "regression_only",
		Files: map[string]string{
			"status_label.py":      "def status_label(status: str, archived: bool) -> str:\n    if archived:\n        return \"archived\"\n    else:\n        if status == \"done\":\n            return \"complete\"\n        else:\n            return \"active\"\n",
			"test_status_label.py": "import unittest\n\nfrom status_label import status_label\n\n\nclass StatusLabelTests(unittest.TestCase):\n    def test_done(self):\n        self.assertEqual(status_label(\"done\", False), \"complete\")\n\n    def test_active(self):\n        self.assertEqual(status_label(\"todo\", False), \"active\")\n\n    def test_archived_priority(self):\n        self.assertEqual(status_label(\"done\", True), \"archived\")\n",
			".aip/verify.json":     "{\"version\":\"aip.verify/v1\",\"id\":\"python-unittest\",\"command\":\"python -B -m unittest discover -s . -p test_*.py -v\",\"timeout_seconds\":120}\n",
		},
	},
}
