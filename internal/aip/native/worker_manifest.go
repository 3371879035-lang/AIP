package native

import (
	"time"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

type workerIdentityProvider interface {
	Identity() contract.WorkerIdentity
}

func buildWorkerRunManifest(runID string, worker aipruntime.Worker, taskView aipruntime.WorkerTaskView, result aipruntime.ExecutionResult, budget contract.BudgetStatus, syntheticProvider string, started, completed time.Time) contract.WorkerRunManifest {
	identity := contract.WorkerIdentity{Worker: "unknown", AdapterVersion: "unknown"}
	if provider, ok := worker.(workerIdentityProvider); ok {
		identity = provider.Identity()
	}
	if syntheticProvider != "" {
		identity.Synthetic = true
		identity.SyntheticProvider = syntheticProvider
	}
	manifest := contract.WorkerRunManifest{
		Version: "aip.worker-run-manifest/v1", RunID: runID,
		ProgramID: taskView.ProgramID, SemanticSHA256: taskView.SemanticSHA256,
		AuditSHA256: taskView.AuditSHA256, GraphSHA256: taskView.GraphSHA256,
		WorkerTaskSHA256: taskView.SHA256, Identity: identity,
		StartedAt: started.UTC().Format(time.RFC3339Nano), CompletedAt: completed.UTC().Format(time.RFC3339Nano),
		Budget: budget, State: result.State, StopReason: result.StopReason,
		HarnessVerified: result.Receipt.HarnessVerified, VerificationSHA256: result.Receipt.ReceiptSHA256,
	}
	for _, attempt := range result.Attempts {
		transcriptHash := ""
		if attempt.WorkerTranscript != "" {
			transcriptHash, _ = contract.SHA256(attempt.WorkerTranscript)
		}
		manifest.Attempts = append(manifest.Attempts, contract.WorkerAttemptManifest{
			Attempt: attempt.Attempt, SessionID: attempt.WorkerSession, CallID: attempt.WorkerCall,
			TranscriptSHA256: transcriptHash, PatchSHA256: attempt.PatchSHA256,
			ChangedPaths: contract.NormalizeStrings(attempt.ChangedPaths), AcceptancePaths: contract.NormalizeStrings(attempt.AcceptancePaths),
			DeliveryPaths: contract.NormalizeStrings(attempt.DeliveryPaths), ScopeValid: attempt.ScopeValid,
			TechnicalPass: attempt.TechnicalPass, CheckerVerdict: attempt.Checker.Verdict,
			PatchArtifact: attempt.PatchArtifact, CommandArtifact: attempt.CommandArtifact,
		})
	}
	manifest.FalseCompletion = manifest.State == contract.StateReady && !manifest.HarnessVerified
	hashView := manifest
	hashView.ManifestSHA256 = ""
	manifest.ManifestSHA256, _ = contract.SHA256(hashView)
	return manifest
}
