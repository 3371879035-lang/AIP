package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/outcome"
)

type appConfig struct {
	Name   string `json:"name"`
	Export struct {
		Enabled   bool   `json:"enabled"`
		Directory string `json:"directory"`
	} `json:"export"`
	RetentionDays int `json:"retention_days"`
}

type unchangedConfig struct {
	Name          string `json:"name"`
	RetentionDays int    `json:"retention_days"`
}

type appConfigHarness struct {
	sourcePath string
	sourceHash string
	expected   unchangedConfig
}

func newAppConfigHarness(t *testing.T, sourcePath string) appConfigHarness {
	t.Helper()
	sourceHash, err := treeHash(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(sourcePath, "expected", "unchanged.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected unchangedConfig
	if err := json.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	return appConfigHarness{sourcePath: sourcePath, sourceHash: sourceHash, expected: expected}
}

func (h appConfigHarness) Verify(_ context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	findings, err := h.verifyPath(request.Candidate.WorkspacePath())
	if err == nil && request.UserRequests != nil {
		// This is a fixed fixture oracle, not a general semantic verifier. Its
		// existing file assertions must assess this request, not create policy
		// from a set of mock Condition labels left over from the old protocol.
		status := outcome.FindingPass
		for _, finding := range findings {
			if finding.Status == outcome.FindingFail {
				status = outcome.FindingFail
				break
			}
			if finding.Status == outcome.FindingUnavailable {
				status = outcome.FindingUnavailable
			}
		}
		findings = append(findings, outcome.Finding{ID: "fixture-task", Condition: request.AcceptanceConditions()[0], Status: status,
			Detail: "The fixed app-config fixture assertions above assess this task. This fixture does not judge arbitrary user semantics."})
	}
	return findings, err
}

func (h appConfigHarness) verifyPath(root string) ([]outcome.Finding, error) {
	findings := []outcome.Finding{
		{ID: "config-readable", Condition: "configuration is valid JSON", Required: true, Status: outcome.FindingUnavailable},
		{ID: "export-enabled", Condition: "export is enabled", Required: true, Status: outcome.FindingUnavailable},
		{ID: "export-directory", Condition: "export directory is output", Required: true, Status: outcome.FindingUnavailable},
		{ID: "unrelated-values", Condition: "preserve unrelated configuration values", Required: true, Status: outcome.FindingUnavailable},
		{ID: "source-unchanged", Condition: "source workspace is unchanged", Required: true, Status: outcome.FindingUnavailable},
	}
	data, readErr := os.ReadFile(filepath.Join(root, "config", "app.json"))
	var config appConfig
	if readErr != nil {
		findings[0].Status = outcome.FindingFail
		findings[0].Detail = readErr.Error()
	} else if err := json.Unmarshal(data, &config); err != nil {
		findings[0].Status = outcome.FindingFail
		findings[0].Detail = err.Error()
	} else {
		findings[0].Status = outcome.FindingPass
		findings[1].Status = status(config.Export.Enabled)
		findings[2].Status = status(config.Export.Directory == "output")
		findings[3].Status = status(config.Name == h.expected.Name && config.RetentionDays == h.expected.RetentionDays)
	}
	currentSourceHash, err := treeHash(h.sourcePath)
	if err != nil {
		findings[4].Status = outcome.FindingUnavailable
		findings[4].Detail = err.Error()
	} else {
		findings[4].Status = status(currentSourceHash == h.sourceHash)
	}
	return findings, nil
}

func status(passed bool) outcome.FindingStatus {
	if passed {
		return outcome.FindingPass
	}
	return outcome.FindingFail
}

func TestAppConfigHarness(t *testing.T) {
	cases := []struct {
		name       string
		mutate     func(t *testing.T, source, candidate string)
		wantFailed string
	}{
		{name: "success", mutate: writeCorrectConfig},
		{name: "wrong values", mutate: func(t *testing.T, _, candidate string) {
			writeConfig(t, candidate, `{"name":"sample","export":{"enabled":false,"directory":"draft"},"retention_days":14}`)
		}, wantFailed: "export-enabled"},
		{name: "missing file", mutate: func(t *testing.T, _, candidate string) {
			if err := os.Remove(filepath.Join(candidate, "config", "app.json")); err != nil {
				t.Fatal(err)
			}
		}, wantFailed: "config-readable"},
		{name: "invalid json", mutate: func(t *testing.T, _, candidate string) {
			writeConfig(t, candidate, `{`)
		}, wantFailed: "config-readable"},
		{name: "unrelated field changed", mutate: func(t *testing.T, _, candidate string) {
			writeConfig(t, candidate, `{"name":"changed","export":{"enabled":true,"directory":"output"},"retention_days":14}`)
		}, wantFailed: "unrelated-values"},
		{name: "source mutation", mutate: func(t *testing.T, source, candidate string) {
			writeCorrectConfig(t, source, candidate)
			if err := os.WriteFile(filepath.Join(source, "changed.txt"), []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, wantFailed: "source-unchanged"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := copyFixture(t)
			candidate := copyFixture(t)
			harness := newAppConfigHarness(t, source)
			tc.mutate(t, source, candidate)
			findings, err := harness.verifyPath(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if len(findings) != 5 {
				t.Fatalf("findings = %d", len(findings))
			}
			failed := map[string]bool{}
			for _, finding := range findings {
				if finding.Status != outcome.FindingPass {
					failed[finding.ID] = true
				}
			}
			if tc.wantFailed == "" && len(failed) != 0 {
				t.Fatalf("unexpected failures: %v", failed)
			}
			if tc.wantFailed != "" && !failed[tc.wantFailed] {
				t.Fatalf("failures = %v, want %s", failed, tc.wantFailed)
			}
		})
	}
}

func writeCorrectConfig(t *testing.T, _, candidate string) {
	t.Helper()
	writeConfig(t, candidate, `{"name":"sample","export":{"enabled":true,"directory":"output"},"retention_days":14}`)
}

func writeConfig(t *testing.T, root, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "config", "app.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}
