package adapter

import (
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

func minimalWorkerRequest() aipruntime.WorkerRequest {
	return aipruntime.WorkerRequest{
		Program: contract.Program{
			Version: contract.Version, ID: "p", State: contract.StateCompiled, Outcome: "fix",
			Capabilities: []contract.Capability{{ID: "cap", ReadPaths: []string{"a.go"}, WritePaths: []string{"a.go"}}},
		},
		WorkspaceRoot: ".", Attempt: 1,
	}
}
