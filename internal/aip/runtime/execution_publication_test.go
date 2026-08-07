package runtime

import (
	"testing"

	"reasonix/internal/aip/contract"
)

func TestPublishAttemptEvidenceRedactsPrivateExecutionData(t *testing.T) {
	attempt := AttemptResult{
		Attempt:          2,
		PatchSHA256:      "patch-hash",
		ChangedPaths:     []string{"internal/aip/example.go"},
		ScopeValid:       true,
		ScopeFindings:    []string{"public finding"},
		TechnicalPass:    false,
		Commands:         []CommandResult{{ID: "test", Command: "go test ./...", Executable: "go", ExitCode: 1, Stderr: "private output", DurationMS: 37}},
		HiddenCommands:   []CommandResult{{ID: "hidden", Command: "secret test", Stdout: "secret"}},
		WorkerTranscript: "attempt-2-worker.jsonl",
		CheckerReview:    checkReview("repair"),
	}
	feedback := &FailureEvidence{Fingerprint: "failure-hash", StopReason: "verification-failed", Findings: []string{"assertion failed"}}

	publication := publishAttemptEvidence(attempt, feedback)
	if publication.PatchSHA256 != "patch-hash" || publication.FailureFingerprint != "failure-hash" {
		t.Fatalf("safe publication lost mechanical evidence: %#v", publication)
	}
	if len(publication.Commands) != 1 || publication.Commands[0].ID != "test" || publication.Commands[0].ExitCode != 1 {
		t.Fatalf("public command status missing: %#v", publication.Commands)
	}
	if publication.Commands[0].ID == "hidden" || publication.CheckerVerdict != "repair" {
		t.Fatalf("hidden result leaked or checker verdict missing: %#v", publication)
	}
}

func checkReview(verdict string) contract.CheckReview {
	return contract.CheckReview{Result: contract.CheckResult{Verdict: verdict}}
}
