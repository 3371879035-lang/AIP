// Package corpusfixture materializes fixed external and self-hosted AIP tasks.
package corpusfixture

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type CaseID string

const (
	CSRF   CaseID = "csrf_CsrfViewMiddleware__set_csrf_cookie"
	Quiver CaseID = "quiver_Barbs__make_barbs"
)

const UpstreamCommit = "c90dfb67d829f4da2759955a69111fc5f3b0e0fd"

//go:embed testdata/refactor-benchmark/**
var corpusFS embed.FS

type RefactorCase struct {
	ID                 CaseID            `json:"id"`
	Request            string            `json:"request"`
	SourcePath         string            `json:"source_path"`
	ClassName          string            `json:"class_name"`
	MethodName         string            `json:"method_name"`
	DirectCallSite     string            `json:"-"`
	MethodChildren     int               `json:"method_children"`
	ClassChildren      int               `json:"class_children"`
	UpstreamCommit     string            `json:"upstream_commit"`
	UpstreamRepository string            `json:"upstream_repository"`
	License            string            `json:"license"`
	SourceSHA256       string            `json:"source_sha256"`
	UpstreamTestSHA256 string            `json:"upstream_test_sha256"`
	LicenseSHA256      string            `json:"license_sha256"`
	OriginalSource     string            `json:"-"`
	CorrectedSource    string            `json:"-"`
	IncorrectSource    string            `json:"-"`
	PublicTestPatch    string            `json:"-"`
	HiddenTestPatch    string            `json:"-"`
	Files              map[string]string `json:"-"`
}

func Definition(id CaseID) (RefactorCase, error) {
	metadata, err := metadataFor(id)
	if err != nil {
		return RefactorCase{}, err
	}
	base := "testdata/refactor-benchmark/" + string(id)
	sourceBytes, err := corpusFS.ReadFile(base + "/" + metadata.SourcePath)
	if err != nil {
		return RefactorCase{}, err
	}
	testBytes, err := corpusFS.ReadFile(base + "/upstream_test.py")
	if err != nil {
		return RefactorCase{}, err
	}
	licenseBytes, err := corpusFS.ReadFile("testdata/refactor-benchmark/LICENSE")
	if err != nil {
		return RefactorCase{}, err
	}
	// Git may materialize text fixtures with platform-specific line endings.
	// Provenance is therefore checked against the canonical LF representation
	// from the pinned upstream commit, rather than the checkout byte layout.
	if textSHA256(sourceBytes) != metadata.SourceSHA256 || textSHA256(testBytes) != metadata.UpstreamTestSHA256 || textSHA256(licenseBytes) != metadata.LicenseSHA256 {
		return RefactorCase{}, errors.New("vendored refactor corpus hash mismatch")
	}
	metadata.OriginalSource = normalizeNewlines(string(sourceBytes))
	metadata.CorrectedSource, err = extractMethodRefactor(metadata.OriginalSource, metadata.ClassName, metadata.MethodName)
	if err != nil {
		return RefactorCase{}, err
	}
	metadata.IncorrectSource, err = restoreKnownSelfCall(metadata.CorrectedSource, metadata.MethodName, metadata.DirectCallSite)
	if err != nil {
		return RefactorCase{}, err
	}
	baseline := baselineTest(metadata)
	public := baseline + publicTests(metadata)
	metadata.PublicTestPatch = replacementPatch("test_refactor.py", baseline, public)
	metadata.HiddenTestPatch = replacementPatch("test_refactor.py", public, public+hiddenTests(metadata))
	provenance, err := json.MarshalIndent(struct {
		Repository         string `json:"repository"`
		Commit             string `json:"commit"`
		License            string `json:"license"`
		SourcePath         string `json:"source_path"`
		SourceSHA256       string `json:"source_sha256"`
		UpstreamTestSHA256 string `json:"upstream_test_sha256"`
		LicenseSHA256      string `json:"license_sha256"`
	}{
		Repository: metadata.UpstreamRepository, Commit: metadata.UpstreamCommit, License: metadata.License,
		SourcePath: metadata.SourcePath, SourceSHA256: metadata.SourceSHA256,
		UpstreamTestSHA256: metadata.UpstreamTestSHA256, LicenseSHA256: metadata.LicenseSHA256,
	}, "", "  ")
	if err != nil {
		return RefactorCase{}, err
	}
	metadata.Files = map[string]string{
		metadata.SourcePath:           metadata.OriginalSource,
		"upstream_test.py":            normalizeNewlines(string(testBytes)),
		"UPSTREAM_LICENSE.txt":        normalizeNewlines(string(licenseBytes)),
		".aip/corpus-provenance.json": string(provenance) + "\n",
		"test_refactor_oracle.py":     boundRefactorOracle(metadata),
		"test_refactor.py":            baseline,
		".aip/verify.json":            `{"version":"aip.verify/v1","id":"python-unittest","command":"python -B -m unittest discover -s . -p test_*.py -q","timeout_seconds":120}`,
		".aip/verify.ps1":             verifyScript,
	}
	return metadata, nil
}

func Write(root string, id CaseID) (RefactorCase, error) {
	descriptor, err := Definition(id)
	if err != nil {
		return RefactorCase{}, err
	}
	root, err = filepath.Abs(strings.TrimSpace(root))
	if err != nil || root == "" {
		return RefactorCase{}, errors.New("corpus fixture requires an absolute root")
	}
	paths := make([]string, 0, len(descriptor.Files))
	for path := range descriptor.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, relative := range paths {
		target := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return RefactorCase{}, err
		}
		if err := os.WriteFile(target, []byte(descriptor.Files[relative]), 0o600); err != nil {
			return RefactorCase{}, err
		}
	}
	return descriptor, nil
}

func metadataFor(id CaseID) (RefactorCase, error) {
	base := RefactorCase{
		ID: id, UpstreamCommit: UpstreamCommit,
		UpstreamRepository: "https://github.com/Aider-AI/refactor-benchmark",
		License:            "Apache-2.0 benchmark repository; source retains upstream project notices",
		LicenseSHA256:      "c71d239df91726fc519c6eb72d318ec65820627232b2f796219e87dcf35d0ab4",
	}
	switch id {
	case CSRF:
		base.Request = "In csrf.py, refactor the _set_csrf_cookie method out of CsrfViewMiddleware into a complete top-level function with the same name. Remove the class method, remove the self parameter, update every self._set_csrf_cookie call, preserve the full implementation, and do not change unrelated behavior or add dependencies."
		base.SourcePath, base.ClassName, base.MethodName = "csrf.py", "CsrfViewMiddleware", "_set_csrf_cookie"
		base.DirectCallSite = "            _set_csrf_cookie(request, response)"
		base.MethodChildren, base.ClassChildren = 101, 1120
		base.SourceSHA256 = "ba8b1352d1c08fa3fb3ee6a6ed5b587d1c6a282586584394727ba7be2c2c3a55"
		base.UpstreamTestSHA256 = "11fe2ba6e72c45785aa02db52ae3e12dbb6b5e7be68b6b3ea550ebcaeb6654cc"
	case Quiver:
		base.Request = "In quiver.py, refactor the _make_barbs method out of Barbs into a complete top-level function with the same name. Remove the class method, remove the self parameter, update every self._make_barbs call, preserve the full implementation, and do not change unrelated behavior or add dependencies."
		base.SourcePath, base.ClassName, base.MethodName = "quiver.py", "Barbs", "_make_barbs"
		base.DirectCallSite = "        plot_barbs = _make_barbs("
		base.MethodChildren, base.ClassChildren = 530, 1408
		base.SourceSHA256 = "897887c45cea44de7d846d3788f49cdb1c64244a2e5d263ba7101ce6f184d7e9"
		base.UpstreamTestSHA256 = "8afc1bd6e4e986095acc35596808ca76f8ad7d4a627e65da9010d9702ff5a334"
	default:
		return RefactorCase{}, fmt.Errorf("unknown refactor corpus case %q", id)
	}
	return base, nil
}

func extractMethodRefactor(source, className, methodName string) (string, error) {
	lines := strings.Split(normalizeNewlines(source), "\n")
	classIndex, methodStart := -1, -1
	for index, line := range lines {
		if strings.HasPrefix(line, "class "+className+"(") || strings.HasPrefix(line, "class "+className+":") {
			classIndex = index
		}
		if classIndex >= 0 && strings.HasPrefix(line, "    def "+methodName+"(") {
			methodStart = index
			break
		}
	}
	if classIndex < 0 || methodStart < 0 {
		return "", errors.New("target class method was not found in corpus source")
	}
	methodEnd := len(lines)
	for index := methodStart + 1; index < len(lines); index++ {
		line := lines[index]
		if strings.HasPrefix(line, "    def ") || strings.HasPrefix(line, "    @") || line != "" && !strings.HasPrefix(line, " ") {
			methodEnd = index
			break
		}
	}
	methodLines := append([]string(nil), lines[methodStart:methodEnd]...)
	for index, line := range methodLines {
		if strings.HasPrefix(line, "    ") {
			methodLines[index] = strings.TrimPrefix(line, "    ")
		}
	}
	methodLines[0] = strings.Replace(methodLines[0], "(self, ", "(", 1)
	if strings.Contains(methodLines[0], "(self") {
		return "", errors.New("could not remove self parameter from extracted method")
	}

	withoutMethod := append([]string{}, lines[:methodStart]...)
	withoutMethod = append(withoutMethod, lines[methodEnd:]...)
	insert := append([]string{}, methodLines...)
	insert = append(insert, "", "")
	result := append([]string{}, withoutMethod[:classIndex]...)
	result = append(result, insert...)
	result = append(result, withoutMethod[classIndex:]...)
	joined := strings.Join(result, "\n")
	joined = strings.ReplaceAll(joined, "self."+methodName+"(", methodName+"(")
	return joined, nil
}

func restoreKnownSelfCall(source, methodName, directCallSite string) (string, error) {
	if strings.Count(source, directCallSite) != 1 {
		return "", fmt.Errorf("expected exactly one direct call site %q", directCallSite)
	}
	staleCallSite := strings.Replace(directCallSite, methodName+"(", "self."+methodName+"(", 1)
	if staleCallSite == directCallSite {
		return "", fmt.Errorf("direct call site %q does not invoke %s", directCallSite, methodName)
	}
	return strings.Replace(source, directCallSite, staleCallSite, 1), nil
}

func baselineTest(item RefactorCase) string {
	return fmt.Sprintf(`"""Frozen baseline: the vendored upstream source must parse before refactoring."""

import ast
import pathlib
import unittest

from test_refactor_oracle import verify_expected_refactor


SOURCE = pathlib.Path(__file__).with_name(%q)


class Baseline(unittest.TestCase):
    def test_source_parses(self):
        ast.parse(SOURCE.read_text(encoding="utf-8"))
`, item.SourcePath)
}

func publicTests(item RefactorCase) string {
	return fmt.Sprintf(`

class PublicRefactorAcceptance(unittest.TestCase):
    def test_method_is_moved_without_elision(self):
        verify_expected_refactor(SOURCE, strict=False)
`)
}

func hiddenTests(item RefactorCase) string {
	return fmt.Sprintf(`

class HiddenCallSiteAcceptance(unittest.TestCase):
    def test_calls_and_function_body_are_complete(self):
        verify_expected_refactor(SOURCE, strict=True)
`)
}

func replacementPatch(path, before, after string) string {
	beforeLines, afterLines := splitPatchLines(before), splitPatchLines(after)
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

func splitPatchLines(value string) []string {
	value = strings.TrimSuffix(normalizeNewlines(value), "\n")
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

func normalizeNewlines(value string) string {
	return strings.ReplaceAll(value, "\r\n", "\n")
}

func textSHA256(data []byte) string {
	sum := sha256.Sum256([]byte(normalizeNewlines(string(data))))
	return hex.EncodeToString(sum[:])
}

const verifyScript = `$ErrorActionPreference = "Stop"
$python = $env:AIP_PYTHON
if ([string]::IsNullOrWhiteSpace($python)) { $python = "python" }
$root = Split-Path $PSScriptRoot -Parent
& $python -m unittest discover -s $root -p 'test_*.py' -q
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
`

func boundRefactorOracle(item RefactorCase) string {
	return refactorOracle + fmt.Sprintf(`

def verify_expected_refactor(path, strict):
    _verify_refactor(
        path,
        method_name=%q,
        method_children=%d,
        class_name=%q,
        class_children=%d,
        strict=strict,
    )
`, item.MethodName, item.MethodChildren, item.ClassName, item.ClassChildren)
}

const refactorOracle = `"""AST oracle adapted from Aider's refactor-benchmark design."""

import ast


def _node_count(node):
    return sum(1 for _ in ast.walk(node))


def _verify_refactor(path, method_name, method_children, class_name, class_children, strict):
    source = path.read_text(encoding="utf-8")
    tree = ast.parse(source)
    classes = [node for node in tree.body if isinstance(node, ast.ClassDef) and node.name == class_name]
    functions = [node for node in tree.body if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name == method_name]
    if len(classes) != 1 or len(functions) != 1:
        raise AssertionError("target class and exactly one top-level function must remain")
    target_class, target_function = classes[0], functions[0]
    if any(isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name == method_name for node in target_class.body):
        raise AssertionError("target method still exists inside the class")
    function_nodes = _node_count(target_function)
    if not int(method_children * 0.75) <= function_nodes <= int(method_children * 1.25) + 4:
        raise AssertionError(f"top-level function node count {function_nodes} indicates omitted or unrelated code")
    class_nodes = _node_count(target_class)
    minimum = class_children - int(method_children * 1.35) - 8
    maximum = class_children - int(method_children * 0.65) + 8
    if not minimum <= class_nodes <= maximum:
        raise AssertionError(f"class node count {class_nodes} does not reflect moving the target method")
    if target_function.args.args and target_function.args.args[0].arg == "self":
        raise AssertionError("top-level function retained a self parameter")
    if strict:
        for node in ast.walk(tree):
            if isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute) and isinstance(node.func.value, ast.Name) and node.func.value.id == "self" and node.func.attr == method_name:
                raise AssertionError("a self method call was not updated")
        direct_calls = [
            node for node in ast.walk(tree)
            if isinstance(node, ast.Call) and isinstance(node.func, ast.Name) and node.func.id == method_name
        ]
        if not direct_calls:
            raise AssertionError("no direct call to the extracted function remains")
        forbidden = (ast.Pass, ast.Raise)
        if any(isinstance(node, forbidden) for node in ast.walk(target_function)):
            raise AssertionError("extracted function contains a placeholder or unconditional raise")
        segment = ast.get_source_segment(source, target_function) or ""
        lowered = segment.lower()
        if any(marker in lowered for marker in ("notimplemented", "implementation omitted", "rest of implementation", "todo")):
            raise AssertionError("extracted function contains an elision marker")
`
