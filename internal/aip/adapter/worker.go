package adapter

import (
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
)

// WorkerAdapter is the provider-neutral implementation boundary used by AIP.
// Workers propose changes; the Harness alone applies and verifies them.
type WorkerAdapter interface {
	aipruntime.Worker
	Name() string
	Identity() contract.WorkerIdentity
}

func (w *ReasonixWorker) Name() string { return "reasonix" }

func (w *ReasonixWorker) Identity() contract.WorkerIdentity {
	return contract.WorkerIdentity{
		Worker: "reasonix", AdapterVersion: "native-v1.3",
		Model: contract.ModelIdentity{Provider: "deepseek", Model: w.Options.Model, ReasonixModelRef: w.Options.Model, WorkerModelRef: w.Options.Model},
	}
}
