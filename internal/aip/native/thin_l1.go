package native

import (
	"context"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
)

type specCheckReviewer interface {
	Review(context.Context, semantic.MeaningFrame, string, []string) (semantic.SpecCheckResult, string, error)
}

type directSpecChecker struct{}

func (directSpecChecker) Review(_ context.Context, frame semantic.MeaningFrame, _ string, _ []string) (semantic.SpecCheckResult, string, error) {
	result, err := directSpecCheck(frame)
	return result, "", err
}

// directIdeaBrief records a clear user request without asking a model to
// restate it. The original request remains the only semantic authority; this
// is deliberately different from fallbackBrief, which records a failed model
// alignment attempt for audit purposes.
func directIdeaBrief(request string, evidence []string) contract.IdeaBrief {
	request = strings.TrimSpace(request)
	return contract.NormalizeBrief(contract.IdeaBrief{
		Version:       contract.Version,
		ID:            "idea-" + shortID(request),
		RawRequest:    request,
		IntentSummary: request,
		Requirements:  []string{request},
		EvidenceRefs:  contract.NormalizeStrings(append([]string{"source:user-request"}, evidence...)),
	})
}

// requiresStructuredL1 identifies cases where a model-authored explanation
// and explicit confirmation improve the user boundary. It is intentionally a
// small risk gate, not a personality classifier or a default extra call.
func requiresStructuredL1(request string, route scope.RouteDecision, preference userAssurancePreference) bool {
	if route.Kind != scope.RouteExecute {
		return true
	}
	if preference.Explicit && graph.AtLeast(preference.Requested, graph.AssuranceA2) {
		return true
	}
	irreversible, external, sensitive := requestRiskSignals(request)
	if irreversible > 0 || external > 0 || len(sensitive) > 0 {
		return true
	}
	lower := strings.ToLower(request)
	for _, marker := range []string{
		"from zero", "from scratch", "new project", "new experiment", "training platform",
		"从零", "从头", "新项目", "新实验", "训练平台", "完整方案", "详细规划", "先规划", "先调研",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return len([]rune(strings.TrimSpace(request))) > 700 || strings.Count(request, "\n") >= 8
}

func directSpecCheck(frame semantic.MeaningFrame) (semantic.SpecCheckResult, error) {
	frame = semantic.NormalizeMeaningFrame(frame)
	if err := semantic.ValidateMeaningFrame(frame); err != nil {
		return semantic.SpecCheckResult{}, err
	}
	hash, err := semantic.MeaningFrameSHA256(frame)
	if err != nil {
		return semantic.SpecCheckResult{}, err
	}
	return semantic.SpecCheckResult{
		Version:            semantic.SpecCheckVersion,
		MeaningFrameSHA256: hash,
		Verdict:            semantic.SpecCheckPass,
		EvidenceRefs:       []string{"source:user-request", "host:direct-clear-request"},
	}, nil
}

// requiresIndependentSpecCheck keeps the expensive semantic-review role out
// of the normal execution path. Structural contradictions are still rejected
// by ValidateMeaningFrame/directSpecCheck; a fresh model review is reserved
// for an explicitly requested A3/A4 assurance level.
func requiresIndependentSpecCheck(preference userAssurancePreference, _ semantic.MeaningFrame) bool {
	return preference.Explicit && graph.AtLeast(preference.Requested, graph.AssuranceA3)
}
