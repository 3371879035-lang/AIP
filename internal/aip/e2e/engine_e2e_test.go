package e2e_test

import "testing"

func TestScenarioB_DirectEngineSuccessIsOwnedByAIP(t *testing.T) {
	assertScenarioASuccessIsOwnedByAIP(t, newScriptedEngine(t, engineScript{
		WorkerMessage: "candidate prepared",
	}))
}
