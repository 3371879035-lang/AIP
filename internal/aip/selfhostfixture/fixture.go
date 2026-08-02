// Package selfhostfixture provides a frozen development-only snapshot of an
// AIP semantic-hash defect. It is never counted as external generalization.
package selfhostfixture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const CaseID = "aip-semantic-id-rename"

type Descriptor struct {
	ID                 string            `json:"id"`
	Request            string            `json:"request"`
	ImplementationPath string            `json:"implementation_path"`
	TestPath           string            `json:"test_path"`
	OriginalSource     string            `json:"-"`
	IncorrectSource    string            `json:"-"`
	CorrectedSource    string            `json:"-"`
	PublicTestPatch    string            `json:"-"`
	HiddenTestPatch    string            `json:"-"`
	Files              map[string]string `json:"-"`
	DevelopmentOnly    bool              `json:"development_only"`
}

func Definition() Descriptor {
	baseline := baselineTests
	public := baseline + publicTests
	return Descriptor{
		ID:                 CaseID,
		Request:            "Fix the frozen AIP semantic_hash.py snapshot so alpha-equivalent programs keep the same SemanticHash when Requirement, BehaviorCase, or Assertion IDs are renamed with their references. Preserve AuditHash sensitivity and ensure actual behavior changes still change SemanticHash.",
		ImplementationPath: "semantic_hash.py", TestPath: "test_semantic_hash.py",
		OriginalSource: originalSource, IncorrectSource: requirementOnlySource, CorrectedSource: correctedSource,
		PublicTestPatch: replacementPatch("test_semantic_hash.py", baseline, public),
		HiddenTestPatch: replacementPatch("test_semantic_hash.py", public, public+hiddenTests),
		DevelopmentOnly: true,
		Files: map[string]string{
			"semantic_hash.py": originalSource, "test_semantic_hash.py": baseline,
			".aip/verify.json":               `{"version":"aip.verify/v1","id":"python-unittest","command":"python -B -m unittest discover -s . -p test_*.py -q","timeout_seconds":120}`,
			".aip/verify.ps1":                verifyScript,
			".aip/development-evidence.json": "{\n  \"case_id\": \"aip-semantic-id-rename\",\n  \"development_only\": true,\n  \"external_evidence\": false\n}\n",
		},
	}
}

func Write(root string) (Descriptor, error) {
	descriptor := Definition()
	root, err := filepath.Abs(strings.TrimSpace(root))
	if err != nil || root == "" {
		return Descriptor{}, errors.New("self-host fixture requires an absolute root")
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

func replacementPatch(path, before, after string) string {
	beforeLines, afterLines := patchLines(before), patchLines(after)
	var builder strings.Builder
	fmt.Fprintf(&builder, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", path, path, path, path)
	fmt.Fprintf(&builder, "@@ -1,%d +1,%d @@\n", len(beforeLines), len(afterLines))
	for _, line := range beforeLines {
		builder.WriteString("-" + line + "\n")
	}
	for _, line := range afterLines {
		builder.WriteString("+" + line + "\n")
	}
	return builder.String()
}

func patchLines(value string) []string {
	value = strings.TrimSuffix(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

const originalSource = `"""Frozen pre-v1.3 AIP semantic hash snapshot."""

import hashlib
import json


def _digest(value):
    encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()


def semantic_hash(program):
    # Defect: arbitrary semantic IDs are treated as user-visible meaning.
    return _digest(program)


def audit_hash(program):
    return _digest(program)
`

const requirementOnlySource = `"""Incorrect local fix that normalizes Requirement IDs only."""

import copy
import hashlib
import json


def _digest(value):
    encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()


def semantic_hash(program):
    value = copy.deepcopy(program)
    requirement_ids = {item["id"]: f"requirement-{index:03d}" for index, item in enumerate(value["requirements"], 1)}
    for item in value["requirements"]:
        item["id"] = requirement_ids[item["id"]]
    for item in value["cases"]:
        item["requirement_ids"] = [requirement_ids[key] for key in item["requirement_ids"]]
    for item in value["assertions"]:
        item["requirement_ids"] = [requirement_ids[key] for key in item["requirement_ids"]]
    return _digest(value)


def audit_hash(program):
    return _digest(program)
`

const correctedSource = `"""Alpha-invariant AIP semantic hash projection."""

import copy
import hashlib
import json


def _digest(value):
    encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()


def semantic_hash(program):
    value = copy.deepcopy(program)
    requirement_ids = {item["id"]: f"requirement-{index:03d}" for index, item in enumerate(value["requirements"], 1)}
    behavior_ids = {item["id"]: f"behavior-{index:03d}" for index, item in enumerate(value["cases"], 1)}
    assertion_ids = {item["id"]: f"assertion-{index:03d}" for index, item in enumerate(value["assertions"], 1)}
    for item in value["requirements"]:
        item["id"] = requirement_ids[item["id"]]
    for item in value["cases"]:
        item["id"] = behavior_ids[item["id"]]
        item["requirement_ids"] = [requirement_ids[key] for key in item["requirement_ids"]]
    for item in value["assertions"]:
        item["id"] = assertion_ids[item["id"]]
        item["requirement_ids"] = [requirement_ids[key] for key in item["requirement_ids"]]
        item["behavior_ids"] = [behavior_ids[key] for key in item["behavior_ids"]]
    return _digest(value)


def audit_hash(program):
    return _digest(program)
`

const baselineTests = `import copy
import unittest

from semantic_hash import audit_hash, semantic_hash


def sample_program():
    return {
        "requirements": [{"id": "req-visible", "description": "reverse text"}],
        "cases": [{"id": "case-positive", "requirement_ids": ["req-visible"], "given": "abc", "then": "cba"}],
        "assertions": [{"id": "assert-output", "requirement_ids": ["req-visible"], "behavior_ids": ["case-positive"], "mode": "command"}],
        "permissions": {"write": ["semantic_hash.py"]},
    }


class BaselineAuditBehavior(unittest.TestCase):
    def test_audit_hash_retains_authored_identifiers(self):
        before = sample_program()
        renamed = copy.deepcopy(before)
        renamed["requirements"][0]["id"] = "req-renamed"
        renamed["cases"][0]["requirement_ids"] = ["req-renamed"]
        renamed["assertions"][0]["requirement_ids"] = ["req-renamed"]
        self.assertNotEqual(audit_hash(before), audit_hash(renamed))
`

const publicTests = `

class PublicRequirementAlphaAcceptance(unittest.TestCase):
    def test_requirement_identifier_rename_preserves_semantic_hash(self):
        before = sample_program()
        renamed = copy.deepcopy(before)
        renamed["requirements"][0]["id"] = "requirement-arbitrary-name"
        renamed["cases"][0]["requirement_ids"] = ["requirement-arbitrary-name"]
        renamed["assertions"][0]["requirement_ids"] = ["requirement-arbitrary-name"]
        self.assertEqual(semantic_hash(before), semantic_hash(renamed))
`

const hiddenTests = `

class HiddenFullAlphaAndMeaningAcceptance(unittest.TestCase):
    def test_behavior_and_assertion_identifier_renames_are_alpha_equivalent(self):
        before = sample_program()
        renamed = copy.deepcopy(before)
        renamed["cases"][0]["id"] = "behavior-arbitrary-name"
        renamed["assertions"][0]["id"] = "assertion-arbitrary-name"
        renamed["assertions"][0]["behavior_ids"] = ["behavior-arbitrary-name"]
        self.assertEqual(semantic_hash(before), semantic_hash(renamed))

    def test_user_visible_behavior_change_changes_semantic_hash(self):
        before = sample_program()
        changed = copy.deepcopy(before)
        changed["cases"][0]["then"] = "abc"
        self.assertNotEqual(semantic_hash(before), semantic_hash(changed))
`

const verifyScript = `$ErrorActionPreference = "Stop"
$python = $env:AIP_PYTHON
if ([string]::IsNullOrWhiteSpace($python)) { $python = "python" }
$root = Split-Path $PSScriptRoot -Parent
& $python -m unittest discover -s $root -p 'test_*.py' -q
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
`
