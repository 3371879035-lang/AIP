package fileadvisorfixture

import (
	"reflect"
	"testing"
)

func TestScriptedVerifierReadsRequirementIDsFromFrozenIntent(t *testing.T) {
	prompt := "Frozen specification inputs:\n{\"intent\":{\"requirements\":[{\"id\":\"req-001\"}]}}\nBaseline:\ngreen"
	if got := requirementIDsFromPrompt(prompt, "Frozen specification inputs:"); !reflect.DeepEqual(got, []string{"req-001"}) {
		t.Fatalf("requirement IDs = %#v", got)
	}
}
