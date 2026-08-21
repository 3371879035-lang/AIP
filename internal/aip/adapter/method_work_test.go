package adapter

import (
	"testing"

	"reasonix/internal/aip/graph"
)

func TestParseMethodWorkResultRequiresPackageAndBoundEvidence(t *testing.T) {
	item := graph.WorkPackage{ID: "inspect-api", Responsibility: graph.WorkResearch, ContextRefs: []string{"repository-index"}, VerificationRefs: []string{"frozen-acceptance"}}
	result, err := parseMethodWorkResult(`{"package_id":"inspect-api","summary":"API requires an adapter","findings":["one boundary"],"artifacts":["api-notes"],"evidence_ids":["repository-index"],"stop_reason":"package-complete"}`, item)
	if err != nil || result.PackageID != item.ID {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := parseMethodWorkResult(`{"package_id":"inspect-api","summary":"claim","evidence_ids":["hidden-overlay"],"stop_reason":"package-complete"}`, item); err == nil {
		t.Fatal("method work cited evidence outside its ContextView")
	}
}

func TestMethodWorkRunnerRejectsWritePackage(t *testing.T) {
	runner := &ReasonixMethodWorkRunner{}
	_, err := runner.Run(t.Context(), t.TempDir(), graph.FrozenTask{}, graph.WorkPackage{ID: "write", Responsibility: graph.WorkL3}, "")
	if err == nil {
		t.Fatal("read-only method runner accepted L3 write authority")
	}
}
