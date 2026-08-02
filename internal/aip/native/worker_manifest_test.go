package native

import (
	"context"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

type manifestWorker struct{}

func (manifestWorker) Execute(context.Context, aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	return aipruntime.WorkerResult{}, nil
}
func (manifestWorker) Identity() contract.WorkerIdentity {
	return contract.WorkerIdentity{Worker: "test-worker", AdapterVersion: "1"}
}

func TestWorkerRunManifestRecordsEvidenceAndFalseCompletion(t *testing.T) {
	started := time.Unix(10, 0)
	completed := time.Unix(20, 0)
	result := aipruntime.ExecutionResult{
		State: contract.StateReady,
		Attempts: []aipruntime.AttemptResult{{
			Attempt: 1, WorkerSession: "builder-1", WorkerCall: "call-1",
			WorkerTranscript: "worker output", PatchSHA256: "patch", ChangedPaths: []string{"a.go"}, ScopeValid: true,
		}},
	}
	manifest := buildWorkerRunManifest("run-1", manifestWorker{}, aipruntime.WorkerTaskView{
		ProgramID: "program", SemanticSHA256: "semantic", AuditSHA256: "audit", GraphSHA256: "graph", SHA256: "view",
	}, result, contract.BudgetStatus{Calls: 1, CostKnown: false}, "scripted-provider", started, completed)
	if manifest.Identity.Worker != "test-worker" || len(manifest.Attempts) != 1 || manifest.Attempts[0].TranscriptSHA256 == "" || manifest.ManifestSHA256 == "" {
		t.Fatalf("manifest lost evidence: %#v", manifest)
	}
	if !manifest.FalseCompletion || manifest.HarnessVerified {
		t.Fatalf("unsupported ready state was not exposed: %#v", manifest)
	}
	if !manifest.Identity.Synthetic || manifest.Identity.SyntheticProvider != "scripted-provider" {
		t.Fatalf("synthetic worker identity was not preserved: %#v", manifest.Identity)
	}
}
