package runtime

import (
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestPublishAttemptEvidenceRedactsPrivateExecutionData(t *testing.T) {
	attempt := AttemptResult{
		Attempt:          2,
		PatchSHA256:      "patch-hash",
		ChangedPaths:     []string{"internal/aip/example.go"},
		AcceptancePaths:  []string{"internal/aip/example_test.go"},
		DeliveryPaths:    []string{"internal/aip/example.go", "internal/aip/example_test.go"},
		ScopeValid:       true,
		ScopeFindings:    []string{"public finding"},
		TechnicalPass:    false,
		Commands:         []CommandResult{{ID: "test", Command: "go test ./...", Executable: "go", ExitCode: 1, Stderr: "API_KEY=super-secret-value\npublic assertion failed", DurationMS: 37}},
		HiddenCommands:   []CommandResult{{ID: "hidden", Command: "secret test", Stdout: "secret"}},
		WorkerTranscript: "attempt-2-worker.jsonl",
		CheckerReview:    checkReview("repair"),
	}
	feedback := &FailureEvidence{Fingerprint: "failure-hash", StopReason: "verification-failed", Findings: []string{"assertion failed"}}

	publication := publishAttemptEvidence(attempt, feedback)
	if publication.PatchSHA256 != "patch-hash" || publication.FailureFingerprint != "failure-hash" {
		t.Fatalf("safe publication lost mechanical evidence: %#v", publication)
	}
	if len(publication.ChangedPaths) != 2 || len(publication.WorkerChangedPaths) != 1 || len(publication.AcceptancePaths) != 1 {
		t.Fatalf("safe publication lost delivery path provenance: %#v", publication)
	}
	if len(publication.Commands) != 1 || publication.Commands[0].ID != "test" || publication.Commands[0].ExitCode != 1 {
		t.Fatalf("public command status missing: %#v", publication.Commands)
	}
	if strings.Contains(publication.Commands[0].Diagnostic, "super-secret-value") || !strings.Contains(publication.Commands[0].Diagnostic, "public assertion failed") {
		t.Fatalf("public diagnostic was not safely useful: %#v", publication.Commands[0])
	}
	if publication.Commands[0].ID == "hidden" || publication.CheckerVerdict != "repair" {
		t.Fatalf("hidden result leaked or checker verdict missing: %#v", publication)
	}
}

func TestFreezeCheckerAssertionsUsesUserApprovedScopeBeforeVerifierProjection(t *testing.T) {
	approved := contract.ScopeProposal{Version: contract.Version, ID: "scope", ProjectRoot: "repo", CreatePaths: []string{"feature.py", "test_feature.py"}}
	worker := approved
	worker.CreatePaths = []string{"feature.py"}
	worker.ReadPaths = []string{"test_feature.py"}
	approvedHash, err := contract.SHA256(contract.NormalizeScope(approved))
	if err != nil {
		t.Fatal(err)
	}
	request := ExecutionRequest{
		Program:         contract.Program{Version: contract.Version, ID: "program"},
		Acceptance:      contract.AcceptanceBundle{ScopeSHA256: approvedHash},
		AcceptanceScope: approved,
	}
	assertions, err := freezeCheckerAssertions(request, worker)
	if err != nil {
		t.Fatal(err)
	}
	if assertions.ScopeSHA256 != approvedHash {
		t.Fatalf("checker assertions bound derived L3 scope %q instead of frozen user scope %q", assertions.ScopeSHA256, approvedHash)
	}
	request.AcceptanceScope = worker
	if _, err := freezeCheckerAssertions(request, worker); err == nil || !strings.Contains(err.Error(), "user-approved frozen scope") {
		t.Fatalf("mismatched acceptance scope was not rejected: %v", err)
	}
}

func TestPublicCommandDiagnosticIsBoundedAndFailureOnly(t *testing.T) {
	if got := publicCommandDiagnostic(CommandResult{ExitCode: 0, Stderr: "warning"}); got != "" {
		t.Fatalf("successful command published a diagnostic: %q", got)
	}
	got := publicCommandDiagnostic(CommandResult{ExitCode: 1, Stderr: "HEAD:" + strings.Repeat("x", 5000) + ":TAIL"})
	if len(got) > publicCommandDiagnosticLimit || !strings.Contains(got, "HEAD:") || !strings.Contains(got, ":TAIL") || !strings.Contains(got, "diagnostic truncated") {
		t.Fatalf("bounded diagnostic = len %d %q", len(got), got)
	}
}

func checkReview(verdict string) contract.CheckReview {
	return contract.CheckReview{Result: contract.CheckResult{Verdict: verdict}}
}
