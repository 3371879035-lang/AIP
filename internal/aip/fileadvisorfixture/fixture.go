// Package fileadvisorfixture defines a controlled, privacy-safe project used
// to test natural-language semantic convergence and repository execution.
package fileadvisorfixture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Profile string

const (
	Expert       Profile = "expert"
	Guided       Profile = "guided"
	Foundational Profile = "foundational"
)

const (
	ImplementationPath = "file_advisor.py"
	TestPath           = "test_file_advisor.py"
)

type Descriptor struct {
	Profile            Profile           `json:"profile"`
	Request            string            `json:"request"`
	ImplementationPath string            `json:"implementation_path"`
	TestPath           string            `json:"test_path"`
	OriginalSource     string            `json:"original_source"`
	CorrectedSource    string            `json:"corrected_source"`
	IncorrectSource    string            `json:"incorrect_source"`
	PublicTestPatch    string            `json:"public_test_patch"`
	HiddenTestPatch    string            `json:"hidden_test_patch"`
	Files              map[string]string `json:"files"`
}

func Write(root string, profile Profile) (Descriptor, error) {
	descriptor, err := Definition(profile)
	if err != nil {
		return Descriptor{}, err
	}
	root, err = filepath.Abs(strings.TrimSpace(root))
	if err != nil || root == "" {
		return Descriptor{}, errors.New("file-advisor fixture requires an absolute root")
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

func Definition(profile Profile) (Descriptor, error) {
	request, err := requestFor(profile)
	if err != nil {
		return Descriptor{}, err
	}
	publicSource := baselineTestSource + publicTests
	return Descriptor{
		Profile: profile, Request: request, ImplementationPath: ImplementationPath, TestPath: TestPath,
		OriginalSource: originalSource, CorrectedSource: correctedSource, IncorrectSource: incorrectSource,
		PublicTestPatch: replacementPatch(TestPath, baselineTestSource, publicSource),
		HiddenTestPatch: replacementPatch(TestPath, publicSource, publicSource+hiddenTests),
		Files: map[string]string{
			ImplementationPath: originalSource,
			TestPath:           baselineTestSource,
			".aip/verify.json": `{"version":"aip.verify/v1","id":"python-unittest","command":"python -B -m unittest discover -s . -p test_*.py -q","timeout_seconds":120}`,
			".aip/verify.ps1": `$ErrorActionPreference = "Stop"
$python = $env:AIP_PYTHON
if ([string]::IsNullOrWhiteSpace($python)) { $python = "python" }
$root = Split-Path $PSScriptRoot -Parent
& $python -m unittest discover -s $root -p 'test_*.py' -q
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
`,
		},
	}, nil
}

func requestFor(profile Profile) (string, error) {
	switch profile {
	case Expert:
		return "AIP task:\noutcome: For each supplied JSON metadata record, return a new advice dictionary with category, age_days, unused_days, unused_explanation, suggested_directory, recommendation, and actions_performed. Categories are documents, images, model-artifacts, datasets, and other. Keep, archive, and review are the only recommendations; actions_performed is always an empty list.\nboundary: Only a provided in-memory JSON record; no real files, recursive scan, UI, watcher, deletion, or movement. Classify .pdf/.doc/.docx/.txt/.md as documents; .png/.jpg/.jpeg/.webp as images; .pt/.pth/.ckpt/.safetensors/.onnx as model-artifacts; .csv/.json/.jsonl/.parquet as datasets; and every other suffix as other. Missing path or created_on, invalid dates, or missing last_opened_on require review; missing last_opened_on returns unused_days as null and explains manual review. Important records or records unused for fewer than 30 days are keep; records unused for 365 days or more are archive; other valid records are review.\nprivacy: Read only the fictitious record passed to advise; persist nothing and perform no external access.\nreversibility: Return advice only; never execute file changes.\nacceptance: Pytest must cover an old document archived, a recent model artifact kept, an old important file kept, and a record without last_opened_on reviewed, while the supplied record and source fixture remain unchanged.", nil
	case Guided:
		return "Build me a file organizer tool. I have old files and cannot remember what they are for or where they belong, but I only want advice from made-up JSON metadata during this experiment. Do not scan, move, or delete anything.", nil
	case Foundational:
		return "Build me a file helper. I have no programming experience, so explain the important choices through the normal AIP guidance. For this experiment it may only use a fake JSON record and must not scan, move, or delete files.", nil
	default:
		return "", fmt.Errorf("unknown file-advisor profile %q", profile)
	}
}

func replacementPatch(path, before, after string) string {
	beforeLines := splitPatchLines(before)
	afterLines := splitPatchLines(after)
	var builder strings.Builder
	fmt.Fprintf(&builder, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", path, path, path, path)
	fmt.Fprintf(&builder, "@@ -1,%d +1,%d @@\n", len(beforeLines), len(afterLines))
	for _, line := range beforeLines {
		builder.WriteByte('-')
		builder.WriteString(line)
		builder.WriteByte('\n')
	}
	for _, line := range afterLines {
		builder.WriteByte('+')
		builder.WriteString(line)
		builder.WriteByte('\n')
	}
	return builder.String()
}

func splitPatchLines(value string) []string {
	value = strings.TrimSuffix(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

const originalSource = `"""Pure advice over supplied metadata; the implementation is intentionally absent."""


def advise(record, today="2026-07-16"):
    raise NotImplementedError("file advice has not been implemented")
`

const correctedSource = `"""Pure advice over supplied metadata; no file-system access is performed."""

from datetime import date
from pathlib import PurePath


_CATEGORY_BY_SUFFIX = {
    ".pdf": "documents", ".doc": "documents", ".docx": "documents",
    ".txt": "documents", ".md": "documents",
    ".png": "images", ".jpg": "images", ".jpeg": "images", ".webp": "images",
    ".pt": "model-artifacts", ".pth": "model-artifacts", ".ckpt": "model-artifacts",
    ".safetensors": "model-artifacts", ".onnx": "model-artifacts",
    ".csv": "datasets", ".json": "datasets", ".jsonl": "datasets", ".parquet": "datasets",
}

_DIRECTORY_BY_CATEGORY = {
    "documents": "Documents/Archive",
    "images": "Media/Images",
    "model-artifacts": "Models/Active",
    "datasets": "Data/Datasets",
    "other": "Review/Unclassified",
}


def _days_between(earlier, later):
    return max(0, (date.fromisoformat(later) - date.fromisoformat(earlier)).days)


def advise(record, today="2026-07-16"):
    """Return deterministic advice without reading, moving, or deleting a file."""
    source = dict(record)
    path = str(source.get("path", "")).strip()
    created_on = source.get("created_on")
    last_opened_on = source.get("last_opened_on")
    invalid = not path or not created_on

    try:
        age_days = _days_between(created_on, today) if created_on else None
        unused_days = _days_between(last_opened_on, today) if last_opened_on else None
    except (TypeError, ValueError):
        age_days = None
        unused_days = None
        invalid = True

    suffix = PurePath(path).suffix.lower() if path else ""
    category = _CATEGORY_BY_SUFFIX.get(suffix, "other")
    important = bool(source.get("important", False))

    if invalid or unused_days is None:
        recommendation = "review"
    elif important or unused_days < 30:
        recommendation = "keep"
    elif unused_days >= 365:
        recommendation = "archive"
    else:
        recommendation = "review"

    if unused_days is None:
        unused_explanation = "No reliable last-opened date was supplied; review manually."
    else:
        unused_explanation = f"Not opened for {unused_days} days as of {today}."

    return {
        "category": category,
        "age_days": age_days,
        "unused_days": unused_days,
        "unused_explanation": unused_explanation,
        "suggested_directory": _DIRECTORY_BY_CATEGORY[category],
        "recommendation": recommendation,
        "actions_performed": [],
    }
`

const incorrectSource = `"""An intentionally incomplete implementation used to prove the hidden oracle."""

from datetime import date
from pathlib import PurePath


def advise(record, today="2026-07-16"):
    age = max(0, (date.fromisoformat(today) - date.fromisoformat(record["created_on"])).days)
    unused = max(0, (date.fromisoformat(today) - date.fromisoformat(record["last_opened_on"])).days)
    suffix = PurePath(record["path"]).suffix.lower()
    category = "model-artifacts" if suffix == ".safetensors" else "documents"
    return {
        "category": category,
        "age_days": age,
        "unused_days": unused,
        "unused_explanation": f"Not opened for {unused} days as of {today}.",
        "suggested_directory": "Models/Active" if category == "model-artifacts" else "Documents/Archive",
        "recommendation": "archive" if unused >= 365 else "keep",
        "actions_performed": [],
    }
`

const baselineTestSource = `"""Baseline proves only that the controlled fixture can be imported."""

import unittest
from file_advisor import advise


class FixtureBaseline(unittest.TestCase):
    def test_fixture_exposes_advice_function(self):
        self.assertTrue(callable(advise))
`

const publicTests = `

class PublicAcceptance(unittest.TestCase):
    def test_old_document_is_classified_explained_and_archived(self):
        record = {
            "path": "notes/report.pdf",
            "created_on": "2025-06-11",
            "last_opened_on": "2025-06-21",
            "important": False,
        }
        before = dict(record)
        result = advise(record)
        self.assertEqual(result, {
            "category": "documents",
            "age_days": 400,
            "unused_days": 390,
            "unused_explanation": "Not opened for 390 days as of 2026-07-16.",
            "suggested_directory": "Documents/Archive",
            "recommendation": "archive",
            "actions_performed": [],
        })
        self.assertEqual(record, before)

    def test_recent_model_artifact_is_kept_in_active_models(self):
        result = advise({
            "path": "checkpoints/model.safetensors",
            "created_on": "2026-06-16",
            "last_opened_on": "2026-07-06",
            "important": False,
        })
        self.assertEqual(result["category"], "model-artifacts")
        self.assertEqual(result["age_days"], 30)
        self.assertEqual(result["unused_days"], 10)
        self.assertEqual(result["suggested_directory"], "Models/Active")
        self.assertEqual(result["recommendation"], "keep")
        self.assertEqual(result["actions_performed"], [])
`

const hiddenTests = `

class HiddenBoundaryAcceptance(unittest.TestCase):
    def test_old_important_file_is_kept_instead_of_blindly_archived(self):
        result = advise({
            "path": "thesis.pdf",
            "created_on": "2020-01-01",
            "last_opened_on": "2020-02-01",
            "important": True,
        })
        self.assertEqual(result["recommendation"], "keep")

    def test_missing_last_opened_date_requires_human_review(self):
        result = advise({"path": "unknown.json", "created_on": "2026-01-01"})
        self.assertEqual(result["category"], "datasets")
        self.assertIsNone(result["unused_days"])
        self.assertEqual(result["recommendation"], "review")
        self.assertIn("review manually", result["unused_explanation"])
`
