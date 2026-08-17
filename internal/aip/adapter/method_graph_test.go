package adapter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
)

func TestParseMethodGraphCandidateBuildsOnlyHostBoundedNodes(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":["compare existing pattern","minimize dependency risk"],"nodes":["generate-alternative","meta-check"],"reason":"novel external behavior"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 || result.Proposal.Alternatives != 2 {
		t.Fatalf("proposal = %+v", result.Proposal)
	}
	if len(result.Proposal.Delta.AddNodes) != 2 || len(result.Proposal.Delta.AddEdges) != 0 {
		t.Fatalf("method graph must contain host-bound nodes only: %+v", result.Proposal.Delta)
	}
	if result.Proposal.Delta.AddNodes[0].ID != "method-alternatives" || result.Proposal.Delta.AddNodes[1].Role != graph.RoleCritic {
		t.Fatalf("host did not assign stable node identity and role: %+v", result.Proposal.Delta.AddNodes)
	}
}

func TestParseMethodGraphCandidateRejectsDowngradeAndUnsupportedNodes(t *testing.T) {
	if _, err := parseMethodGraphCandidate(`{"assurance":"A1","alternatives":[],"nodes":[],"reason":"too little"}`, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("planner downgraded the deterministic assurance floor")
	}
	if _, err := parseMethodGraphCandidate(`{"assurance":"A0","alternatives":[],"nodes":["builder"],"reason":"bypass"}`, graph.TaskVector{}); err == nil {
		t.Fatal("planner requested a work node")
	}
}

func TestParseMethodGraphCandidateCapsUnprovenA4Escalation(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A4","alternatives":[],"nodes":[],"reason":"novel but contained work"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 {
		t.Fatalf("planner assurance = %s, want host-capped A3", result.Proposal.Assurance)
	}
}

func TestParseMethodGraphCandidateTurnsCapabilityNeedIntoReadOnlyResearchNode(t *testing.T) {
	result, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"compare official GitHub documentation for a read-only dependency analyzer","reason":"current project evidence is insufficient"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	if result.CapabilityNeed == "" || len(result.Proposal.Delta.AddNodes) != 1 {
		t.Fatalf("capability need did not create bounded research request: %+v", result)
	}
	node := result.Proposal.Delta.AddNodes[0]
	if node.Kind != graph.NodeResearch || node.Role != graph.RoleAligner || !contains(node.Contract.ForbiddenPowers, "install-capability") {
		t.Fatalf("capability request exceeded read-only boundary: %+v", node)
	}
}

func TestCompleteMethodGraphResultRetainsCapabilityNeed(t *testing.T) {
	planned, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"compare an official read-only analyzer","reason":"current evidence is insufficient"}`, graph.TaskVector{Novelty: 2})
	if err != nil {
		t.Fatal(err)
	}
	completed := completeMethodGraphResult(planned, "session.jsonl", "transcript")
	if completed.CapabilityNeed != planned.CapabilityNeed {
		t.Fatalf("capability need was dropped: got %q want %q", completed.CapabilityNeed, planned.CapabilityNeed)
	}
	if completed.SessionID != "session.jsonl" || completed.Transcript != "transcript" {
		t.Fatalf("session evidence was not attached: %+v", completed)
	}
}

func TestParseMethodGraphCandidateRejectsMultilineCapabilityNeed(t *testing.T) {
	if _, err := parseMethodGraphCandidate(`{"assurance":"A3","alternatives":[],"nodes":[],"capability_need":"research this\nthen install it","reason":"evidence missing"}`, graph.TaskVector{Novelty: 2}); err == nil {
		t.Fatal("multiline capability need was accepted")
	}
}

func TestParseMethodGraphCandidateAcceptsOneFencedJSONObject(t *testing.T) {
	result, err := parseMethodGraphCandidate("```json\n{\"assurance\":\"A2\",\"alternatives\":[],\"nodes\":[],\"capability_need\":\"\",\"reason\":\"cross-file change\"}\n```", graph.TaskVector{Scope: 2})
	if err != nil || result.Proposal.Assurance != graph.AssuranceA2 {
		t.Fatalf("fenced method graph = %+v err=%v", result, err)
	}
}

func TestParseMethodGraphCandidateClassifiesOnlyJSONShapeAsFormatFailure(t *testing.T) {
	_, err := parseMethodGraphCandidate("The task needs a careful plan.", graph.TaskVector{Scope: 2})
	if !errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("plain prose error = %v, want method graph format classification", err)
	}

	_, err = parseMethodGraphCandidate(`{"assurance":"A2","alternatives":[],"nodes":["builder"],"reason":"bypass"}`, graph.TaskVector{Scope: 2})
	if err == nil || errors.Is(err, ErrMethodGraphFormat) {
		t.Fatalf("authority violation must remain a semantic hard failure: %v", err)
	}
}

func TestMethodGraphFallbackUsesHostFloorWithoutOptionalAuthority(t *testing.T) {
	formatErr := fmt.Errorf("first output: %w", ErrMethodGraphFormat)
	result, err := fallbackMethodGraphResult(
		graph.TaskVector{Novelty: 2},
		"repair-session.jsonl",
		"combined transcript",
		formatErr,
		fmt.Errorf("repair output: %w", ErrMethodGraphFormat),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Degraded || result.DegradationReason == "" {
		t.Fatalf("fallback degradation was not explicit: %+v", result)
	}
	if result.Proposal.Assurance != graph.AssuranceA3 || result.Proposal.Alternatives != 0 {
		t.Fatalf("fallback did not use deterministic floor: %+v", result.Proposal)
	}
	if len(result.Proposal.Delta.AddNodes) != 0 || len(result.Proposal.Delta.AddEdges) != 0 || result.CapabilityNeed != "" {
		t.Fatalf("fallback manufactured optional authority: %+v", result)
	}
	if result.SessionID != "repair-session.jsonl" || result.Transcript != "combined transcript" {
		t.Fatalf("fallback dropped model-call evidence: %+v", result)
	}
}

func TestMethodGraphFallbackDoesNotMaskOperationalOrSemanticFailure(t *testing.T) {
	formatErr := fmt.Errorf("first output: %w", ErrMethodGraphFormat)
	if _, err := fallbackMethodGraphResult(graph.TaskVector{Scope: 2}, "session", "transcript", formatErr, context.DeadlineExceeded); err == nil {
		t.Fatal("model timeout was converted into a host fallback")
	}
	semanticErr := errors.New("method graph requested unsupported node kind builder")
	if _, err := fallbackMethodGraphResult(graph.TaskVector{Scope: 2}, "session", "transcript", formatErr, semanticErr); err == nil {
		t.Fatal("semantic authority violation was converted into a host fallback")
	}
}

func TestMethodGraphPromptStatesMechanicalAssuranceFloor(t *testing.T) {
	prompt, err := methodGraphPrompt(graph.FrozenTask{Goal: "g", Requirements: []string{"r"}}, graph.TaskVector{VerificationGap: 3})
	if err != nil || !strings.Contains(prompt, "minimum assurance is A4") {
		t.Fatalf("method graph prompt did not state assurance floor: %q err=%v", prompt, err)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
