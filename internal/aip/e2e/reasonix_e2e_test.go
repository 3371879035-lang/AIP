package e2e_test

import (
	"testing"
)

func TestScenarioB_ReasonixWorkerSuccessIsOwnedByAIP(t *testing.T) {
	assertScenarioASuccessIsOwnedByAIP(t, newReasonixScriptRuntime(t, runtimeScript{WorkerMessage: "candidate prepared"}))
}
