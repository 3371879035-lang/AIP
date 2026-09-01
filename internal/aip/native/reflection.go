package native

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
)

const broadAcceptanceCaseThreshold = 4

var dependencyNegationPattern = regexp.MustCompile(`(?i)\b(?:do not|don't|must not|never)\b[^.!?\n]{0,160}\b(?:add|introduce|install)\b[^.!?\n]{0,32}\b(?:dependencies|dependency|packages?)\b`)
var chineseDependencyNegationPattern = regexp.MustCompile(`(?:不|不要|禁止|不得|不应|无需|仅|只)[^。；，、\n]{0,24}(?:依赖|包|库)`)

func researchSignals(request string) reflection.ResearchSignals {
	lower := strings.ToLower(request)
	contains := func(values ...string) bool {
		for _, value := range values {
			if strings.Contains(lower, strings.ToLower(value)) {
				return true
			}
		}
		return false
	}
	dependencyMentioned := contains("依赖", "框架", "库", "安装", "dependency", "dependencies", "framework", "library", "package")
	dependencyRejected := contains(
		"不新增依赖", "不添加依赖", "不要添加依赖", "禁止新增依赖", "仅使用标准库", "只用标准库",
		"do not add dependencies", "do not add a dependency", "without dependencies", "without external dependency", "no external dependency", "no external packages", "standard-library-only", "standard library only", "stdlib only",
	) || dependencyNegationPattern.MatchString(request) || chineseDependencyNegationPattern.MatchString(request)
	return reflection.ResearchSignals{
		UserRequested:      explicitResearchRequested(request),
		ExternalFact:       contains("最新", "当前版本", "api", "兼容", "协议", "latest", "current version", "compatibility"),
		NewDependency:      dependencyMentioned && !dependencyRejected,
		UnfamiliarApproach: contains("陌生", "不熟悉", "unknown approach", "unfamiliar"),
		PerformanceClaim:   contains("性能", "速度", "延迟", "吞吐", "performance", "latency", "throughput"),
		// A privacy boundary (for example, "do not read private files") is a
		// constraint, not evidence that an isolated local task needs web research.
		// Privacy compliance questions still trigger through ExternalFact,
		// UserRequested, or an explicit legal/security term.
		SecurityOrLegal:      contains("安全", "法律", "许可证", "security", "legal", "license"),
		ArchitectureDecision: contains("架构", "平台", "系统设计", "architecture", "platform", "system design"),
	}
}

func reflectionFailureReason(trigger reflection.ResearchTrigger, err error) string {
	if err == nil {
		return ""
	}
	reason := strings.TrimSpace(err.Error())
	if trigger.Required {
		return "research-unavailable:" + reason
	}
	return reason
}

// requiresAcceptanceCritic scales the independent CheckGraph without forcing
// a simple implementation through the full L1/L2/L3 planning chain. High
// assurance work always receives an adversarial pre-work check. Lower
// assurance work receives one only when the Verifier has exposed enough
// distinct behavior boundaries that a single public failing test cannot be
// credible evidence for the whole frozen acceptance plan.
func requiresAcceptanceCritic(assurance graph.AssuranceLevel, plan contract.AcceptancePlan) (bool, string) {
	if graph.AtLeast(assurance, graph.AssuranceA3) {
		return true, "assurance-route"
	}
	if plan.Mode == contract.VerificationGeneratedFailure && acceptanceBreadth(plan) >= broadAcceptanceCaseThreshold {
		return true, "broad-acceptance-route"
	}
	return false, "complexity-route-simple"
}

func acceptanceBreadth(plan contract.AcceptancePlan) int {
	requirements := make(map[string]struct{})
	for _, behavior := range plan.Cases {
		for _, requirementID := range behavior.RequirementIDs {
			if requirementID = strings.TrimSpace(requirementID); requirementID != "" {
				requirements[requirementID] = struct{}{}
			}
		}
	}
	if len(requirements) > len(plan.Cases) {
		return len(requirements)
	}
	return len(plan.Cases)
}

// mayDeferAcceptanceCritic keeps a missing pre-work counterexample attempt
// honest without letting an isolated, reversible A3 task stall forever. The definitive
// L2 Critic still evaluates L3's published outcome after Harness evidence.
// A4 and semantic/authority failures remain hard stops.
func mayDeferAcceptanceCritic(assurance graph.AssuranceLevel, err error) bool {
	if assurance != graph.AssuranceA3 {
		return false
	}
	// No hidden overlay exists when the model reaches the finite client reasoning
	// guard. For a reversible A3 task, treat that exactly like the bounded
	// pre-work timeout: defer rather than convert a safety guard into a false
	// human-review dead end. Harness plus the post-work L2 Critic remain required.
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, aipruntime.ErrAcceptanceCriticInconclusive) || agent.IsReasoningByteLimitExceeded(err)
}
