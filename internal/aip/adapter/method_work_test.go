package adapter

import (
	"errors"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
)

func TestParseMethodWorkResultRequiresPackageAndBoundEvidence(t *testing.T) {
	item := graph.WorkPackage{ID: "inspect-api", Responsibility: graph.WorkResearch, ContextRefs: []string{"repository-index"}, VerificationRefs: []string{"frozen-acceptance"}}
	result, err := parseMethodWorkResult(`{"package_id":"inspect-api","summary":"API requires an adapter","findings":["one boundary"],"artifacts":["api-notes"],"evidence_ids":["repository-index"],"stop_reason":"package-complete"}`, item)
	if err != nil || result.PackageID != item.ID {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := parseMethodWorkResult(`{"package_id":"inspect-api","summary":"claim","evidence_ids":["hidden-overlay"],"stop_reason":"package-complete"}`, item); !errors.Is(err, ErrMethodWorkEvidence) {
		t.Fatalf("method work evidence error = %v", err)
	}
}

func TestParseMethodWorkResultMarksProseAsRepairableFormatFailure(t *testing.T) {
	item := graph.WorkPackage{ID: "inspect-api", Responsibility: graph.WorkResearch, ContextRefs: []string{"repository-index"}}
	_, err := parseMethodWorkResult("Here is the result:\n{\"package_id\":\"inspect-api\"}", item)
	if !errors.Is(err, ErrMethodWorkFormat) {
		t.Fatalf("prose-wrapped JSON error = %v", err)
	}
}

func TestMethodWorkFormatRepairPromptKeepsEvidenceBounded(t *testing.T) {
	item := graph.WorkPackage{ID: "inspect-api", ContextRefs: []string{"repository-index"}, VerificationRefs: []string{"frozen-acceptance"}}
	prompt, err := methodWorkFormatRepairPrompt(item, "prose then invalid JSON", ErrMethodWorkEvidence)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Do not call tools", "repository-index", "frozen-acceptance", "hidden-overlay"} {
		if want == "hidden-overlay" && strings.Contains(prompt, want) {
			t.Fatalf("repair prompt leaked unavailable evidence: %q", prompt)
		}
		if want != "hidden-overlay" && !strings.Contains(prompt, want) {
			t.Fatalf("repair prompt omitted %q: %q", want, prompt)
		}
	}
}

func TestMethodWorkPromptTreatsPublishedDependenciesAsContextRatherThanFiles(t *testing.T) {
	prompt, err := methodWorkPrompt(graph.FrozenTask{Goal: "review the design"}, graph.WorkPackage{ID: "critique", ContextRefs: []string{"design artifact"}}, `{"published_method_evidence":[{"package_id":"design"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"published_method_evidence", "not as filesystem paths", "unless that artifact is separately listed"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("method work prompt omitted %q: %q", want, prompt)
		}
	}
}

func TestMethodWorkRunnerRejectsWritePackage(t *testing.T) {
	runner := &ReasonixMethodWorkRunner{}
	_, err := runner.Run(t.Context(), t.TempDir(), graph.FrozenTask{}, nil, graph.WorkPackage{ID: "write", Responsibility: graph.WorkL3}, "")
	if err == nil {
		t.Fatal("read-only method runner accepted L3 write authority")
	}
}
