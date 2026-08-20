package runtime

import (
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

func TestPublishAttemptEvidenceRedactsPrivateExecutionData(t *testing.T) {
	attempt := AttemptResult{
		Attempt:         2,
		PatchSHA256:     "patch-hash",
		ChangedPaths:    []string{"internal/aip/example.go"},
		AcceptancePaths: []string{"internal/aip/example_test.go"},
		DeliveryPaths:   []string{"internal/aip/example.go", "internal/aip/example_test.go"},
		ScopeValid:      true,
		ScopeFindings:   []string{"public finding"},
		TechnicalPass:   false,
		Commands: []CommandResult{{
			ID: "test", Command: "go test ./...", Executable: "go", ExitCode: 1,
			Stdout: "No module named 'hok.common' from D:\\AI编程项目\\private-workspace",
			Stderr: "FutureWarning\nAPI_KEY=super-secret-value\npublic assertion failed", DurationMS: 37,
			RuntimeEnvironment: &graph.RuntimeEnvironmentReceipt{
				ContractHash: "runtime-contract", ImageReference: "python:3.11", WorkingDirectory: "/workspace",
				Mounts:                 []graph.RuntimeMount{{HostPath: "C:\\Users\\huani\\private-workspace", ContainerPath: "/workspace"}},
				ExpectedContainerPaths: []string{"/workspace/train.py"}, InspectVerified: true, HostGenerated: true,
			},
		}},
		HiddenCommands: []CommandResult{{ID: "hidden", Command: "secret test", Stdout: "secret"}},
		Observations: []observation.Receipt{{
			PlanID: "public-plan", Target: semantic.TargetWindows, Observer: "uia", ObserverVersion: "1", Passed: true, Status: observation.StatusPassed,
			Cases: []observation.CaseReceipt{{CaseID: "public-case", Passed: true}},
		}},
		HiddenObservations: []observation.Receipt{{
			PlanID: "secret-hidden-plan", Target: semantic.TargetWindows, Observer: "uia", Passed: false,
			Cases: []observation.CaseReceipt{{CaseID: "secret-hidden-case", StopReason: "secret-hidden-detail"}},
		}},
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
	command := publication.Commands[0]
	if strings.Contains(command.Stdout, "private-workspace") || strings.Contains(command.Stdout, "D:") || !strings.Contains(command.Stdout, "No module named 'hok.common'") {
		t.Fatalf("public stdout was not safely useful: %#v", command)
	}
	if strings.Contains(command.Stderr, "super-secret-value") || !strings.Contains(command.Stderr, "public assertion failed") {
		t.Fatalf("public stderr was not safely useful: %#v", command)
	}
	if command.RuntimeEnvironment == nil || command.RuntimeEnvironment.WorkingDirectory != "/workspace" || len(command.RuntimeEnvironment.Mounts) != 1 || command.RuntimeEnvironment.Mounts[0].ContainerPath != "/workspace" {
		t.Fatalf("safe runtime environment projection missing: %#v", command.RuntimeEnvironment)
	}
	if publication.Commands[0].ID == "hidden" || publication.CheckerVerdict != "repair" {
		t.Fatalf("hidden result leaked or checker verdict missing: %#v", publication)
	}
	if len(publication.Observations) != 1 || publication.Observations[0].PlanID != "public-plan" || publication.Observations[0].CaseCount != 1 || publication.Observations[0].PassedCaseCount != 1 {
		t.Fatalf("public observation summary missing: %#v", publication.Observations)
	}
	encoded, err := json.Marshal(publication)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "secret-hidden") || strings.Contains(string(encoded), "public-case") || strings.Contains(string(encoded), "private-workspace") || strings.Contains(string(encoded), "super-secret-value") {
		t.Fatalf("observation publication leaked hidden or case-level evidence: %s", encoded)
	}
	publicFailure := publicFailureEvidence(&FailureEvidence{
		Fingerprint: "failure-hash", StopReason: "verification-failed", Commands: attempt.Commands,
		Findings: []string{"failed under D:\\AI编程项目\\private-workspace", "API_KEY=super-secret-value"},
	})
	encoded, err = json.Marshal(publicFailure)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-workspace", "super-secret-value", "D:\\AI编程项目"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public failure artifact leaked %q: %s", forbidden, encoded)
		}
	}
	if !strings.Contains(string(encoded), "No module named 'hok.common'") || !strings.Contains(string(encoded), "public assertion failed") {
		t.Fatalf("public failure artifact lost independently useful output: %s", encoded)
	}
}

func TestHiddenFailureFindingsDoNotRevealOracleSemantics(t *testing.T) {
	overlay := FrozenHiddenOverlay{
		Cases:            []contract.BehaviorCase{{ID: "secret-latest-proposal", Then: "choose the newest unexpired proposal"}},
		InteractionCases: []contract.InteractionCase{{ID: "secret-action-mask"}},
	}
	findings := hiddenFailureFindings(overlay)
	encoded := strings.Join(findings, "\n")
	for _, forbidden := range []string{"secret-latest-proposal", "newest unexpired", "secret-action-mask"} {
		if strings.Contains(encoded, forbidden) {
			t.Fatalf("hidden oracle leaked %q through repair evidence: %q", forbidden, encoded)
		}
	}
	if !strings.Contains(encoded, "hidden verification failed") {
		t.Fatalf("hidden failure signal was lost: %q", encoded)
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

func TestPublicCommandOutputsAreIndependentBoundedAndFailureOnly(t *testing.T) {
	success := CommandResult{ExitCode: 0, Stdout: "ordinary output", Stderr: "warning"}
	if got := publicCommandOutput(success, success.Stdout); got != "" {
		t.Fatalf("successful command published stdout: %q", got)
	}
	failed := CommandResult{ExitCode: 1, Stdout: "HEAD:" + strings.Repeat("x", 5000) + ":TAIL", Stderr: "FutureWarning"}
	stdout := publicCommandOutput(failed, failed.Stdout)
	stderr := publicCommandOutput(failed, failed.Stderr)
	if len(stdout) > publicCommandOutputLimit || !strings.Contains(stdout, "HEAD:") || !strings.Contains(stdout, ":TAIL") || !strings.Contains(stdout, "output truncated") {
		t.Fatalf("bounded stdout = len %d %q", len(stdout), stdout)
	}
	if stderr != "FutureWarning" {
		t.Fatalf("stderr was not preserved independently: %q", stderr)
	}
}

func TestFailureEvidenceFingerprintIgnoresDurationButDistinguishesDiagnostics(t *testing.T) {
	first := failureEvidence("verification-failed", []CommandResult{{
		ID: "smoke", ExitCode: 1, DurationMS: 100, Stderr: "module import failed",
	}}, nil)
	same := failureEvidence("verification-failed", []CommandResult{{
		ID: "smoke", ExitCode: 1, DurationMS: 900, Stderr: "module import failed",
	}}, nil)
	changed := failureEvidence("verification-failed", []CommandResult{{
		ID: "smoke", ExitCode: 1, DurationMS: 100, Stderr: "shape mismatch",
	}}, nil)
	if first.Fingerprint == "" || first.Fingerprint != same.Fingerprint {
		t.Fatalf("runtime duration changed an equivalent failure fingerprint: %#v %#v", first, same)
	}
	if first.Fingerprint == changed.Fingerprint {
		t.Fatalf("different public diagnostics collapsed to one fingerprint: %q", first.Fingerprint)
	}
}

func TestAttemptFailureEvidenceUsesPublicFailureWhenHiddenVerificationDidNotRun(t *testing.T) {
	attempt := AttemptResult{
		HiddenVerification: HiddenVerificationNotRun,
		Commands:           []CommandResult{{ID: "smoke", ExitCode: 1, Stderr: "public smoke failed"}},
	}
	feedback := attemptFailureEvidence(attempt, FrozenHiddenOverlay{SHA256: "hidden"})
	if feedback.StopReason != "verification-failed" || len(feedback.Commands) != 1 {
		t.Fatalf("unrun hidden verification masked the public failure: %#v", feedback)
	}
	changed := attempt
	changed.Commands = []CommandResult{{ID: "smoke", ExitCode: 1, Stderr: "different public failure"}}
	if feedback.Fingerprint == attemptFailureEvidence(changed, FrozenHiddenOverlay{SHA256: "hidden"}).Fingerprint {
		t.Fatal("different public failures collapsed while hidden verification was not run")
	}
}

func checkReview(verdict string) contract.CheckReview {
	return contract.CheckReview{Result: contract.CheckResult{Verdict: verdict}}
}
