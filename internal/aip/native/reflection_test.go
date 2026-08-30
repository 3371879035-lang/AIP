package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestResearchSignalsAreRiskTriggered(t *testing.T) {
	local := researchSignals("Fix the off-by-one bug in parser.go")
	if local.UserRequested || local.NewDependency || local.ArchitectureDecision || local.SecurityOrLegal {
		t.Fatalf("local fix unexpectedly required research: %+v", local)
	}

	risky := researchSignals("联网搜索 GitHub，选择一个最新安全框架并评估性能和许可证")
	if !risky.UserRequested || !risky.NewDependency || !risky.PerformanceClaim || !risky.SecurityOrLegal || !risky.ExternalFact {
		t.Fatalf("risk signals were missed: %+v", risky)
	}
}

func TestResearchSignalsDoNotTreatRejectedDependencyAsNewDependency(t *testing.T) {
	for _, request := range []string{
		"Fix the parser and do not add dependencies.",
		"Refactor the method, preserve behavior, and do not change unrelated behavior or add dependencies.",
		"实现文件建议器，不新增依赖，也不访问网络。",
		"请不要安装任何依赖，只做本地调研。",
		"Build a standard-library-only helper with no external packages.",
	} {
		if signals := researchSignals(request); signals.NewDependency {
			t.Fatalf("negative dependency constraint triggered research: %q => %+v", request, signals)
		}
	}
}

func TestResearchSignalsDoNotTreatLocalPrivacyBoundaryAsResearch(t *testing.T) {
	request := "Read only the supplied in-memory records. privacy: do not read private files, use the network, or add dependencies."
	signals := researchSignals(request)
	if signals.SecurityOrLegal || reflection.AssessResearch(signals).Required {
		t.Fatalf("local privacy constraint unexpectedly required research: %+v", signals)
	}
}

func TestResearchSignalsRecognizesChineseResearchAndStandardLibraryBoundary(t *testing.T) {
	signals := researchSignals("请联网搜索 GitHub 上最新的安全框架，评估许可证和兼容性；但只用标准库，不要添加依赖。")
	if !signals.UserRequested || !signals.ExternalFact || !signals.SecurityOrLegal {
		t.Fatalf("Chinese research signals were not detected: %+v", signals)
	}
	if signals.NewDependency {
		t.Fatalf("standard-library boundary was mistaken for a dependency request: %+v", signals)
	}
}

func TestResearchSignalsDoNotTreatOfflineConstraintAsBrowseRequest(t *testing.T) {
	signals := researchSignals("做一个不联网、把图片转成 PDF 的小工具，文件保存在下载目录。")
	if signals.UserRequested || reflection.AssessResearch(signals).Required {
		t.Fatalf("offline local task unexpectedly requested research: %+v", signals)
	}
}

func TestRequiredResearchFailureHasStableStopReason(t *testing.T) {
	reason := reflectionFailureReason(reflection.ResearchTrigger{Required: true}, errors.New("network timeout"))
	if !strings.HasPrefix(reason, "research-unavailable:") {
		t.Fatalf("reason = %q", reason)
	}
	if got := reflectionFailureReason(reflection.ResearchTrigger{}, errors.New("invalid report")); got != "invalid report" {
		t.Fatalf("local reflection reason = %q", got)
	}
}

func TestAcceptanceCriticTimeoutMayDeferOnlyForReversibleA3Work(t *testing.T) {
	timeout := fmt.Errorf("model-call-timeout: %w", context.DeadlineExceeded)
	if !mayDeferAcceptanceCritic(graph.AssuranceA3, timeout) {
		t.Fatal("A3 model timeout must defer to the Harness and outcome Critic gates")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA4, timeout) {
		t.Fatal("A4 model timeout must remain a hard stop")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA3, errors.New("invalid critic output")) {
		t.Fatal("non-timeout Critic failures must remain hard stops")
	}
}

func TestAcceptanceCriticRoutesByAssuranceOrAcceptanceBreadth(t *testing.T) {
	compact := contract.AcceptancePlan{
		Mode:  contract.VerificationGeneratedFailure,
		Cases: []contract.BehaviorCase{{ID: "positive"}, {ID: "boundary"}},
	}
	if required, reason := requiresAcceptanceCritic(graph.AssuranceA1, compact); required || reason != "complexity-route-simple" {
		t.Fatalf("compact A1 acceptance unexpectedly required Critic: required=%t reason=%q", required, reason)
	}

	broad := contract.AcceptancePlan{Mode: contract.VerificationGeneratedFailure}
	for _, id := range []string{"positive", "boundary-1", "boundary-2", "negative"} {
		broad.Cases = append(broad.Cases, contract.BehaviorCase{ID: id})
	}
	if required, reason := requiresAcceptanceCritic(graph.AssuranceA1, broad); !required || reason != "broad-acceptance-route" {
		t.Fatalf("broad A1 acceptance did not require isolated Critic: required=%t reason=%q", required, reason)
	}

	merged := contract.AcceptancePlan{
		Mode: contract.VerificationGeneratedFailure,
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-001", "req-003"}},
			{ID: "regression", RequirementIDs: []string{"req-002", "req-003"}},
			{ID: "boundary", RequirementIDs: []string{"req-004"}},
		},
	}
	if required, reason := requiresAcceptanceCritic(graph.AssuranceA1, merged); !required || reason != "broad-acceptance-route" {
		t.Fatalf("merged A1 acceptance hid broad requirement coverage: required=%t reason=%q", required, reason)
	}

	if required, reason := requiresAcceptanceCritic(graph.AssuranceA3, compact); !required || reason != "assurance-route" {
		t.Fatalf("A3 acceptance lost the assurance Critic route: required=%t reason=%q", required, reason)
	}
}

func TestAcceptanceCriticReasoningLimitMayDeferOnlyForReversibleA3Work(t *testing.T) {
	limit := fmt.Errorf("critic-error: %w", agent.ErrReasoningByteLimitExceeded)
	if !mayDeferAcceptanceCritic(graph.AssuranceA3, limit) {
		t.Fatal("A3 reasoning guard must defer to the Harness and outcome Critic gates")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA4, limit) {
		t.Fatal("A4 reasoning guard must remain a hard stop")
	}
}

func TestAcceptanceCriticTruncatedPatchRepairMayDeferOnlyForReversibleA3Work(t *testing.T) {
	truncated := fmt.Errorf("critic-hidden-test-patch-repair-failed: %w", io.ErrUnexpectedEOF)
	if !mayDeferAcceptanceCritic(graph.AssuranceA3, truncated) {
		t.Fatal("A3 truncated critic patch repair must defer to Harness and outcome Critic")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA4, truncated) {
		t.Fatal("A4 truncated critic patch repair must remain a hard stop")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA3, errors.New("critic-hidden-test-patch-repair-changed-counterexample")) {
		t.Fatal("semantic or authority-changing critic repair must remain a hard stop")
	}
}

func TestAcceptanceCriticInconclusiveMayDeferOnlyForReversibleA3Work(t *testing.T) {
	inconclusive := fmt.Errorf("critic-error: %w", aipruntime.ErrAcceptanceCriticInconclusive)
	if !mayDeferAcceptanceCritic(graph.AssuranceA3, inconclusive) {
		t.Fatal("A3 inconclusive Critic must defer to Harness and L2 OutcomeCritic")
	}
	if mayDeferAcceptanceCritic(graph.AssuranceA4, inconclusive) {
		t.Fatal("A4 inconclusive Critic must remain a hard stop")
	}
}

func TestAcceptanceCriticDeferralArtifactUsesSessionSafeName(t *testing.T) {
	projectRoot := t.TempDir()
	store, err := aipruntime.NewSessionStore(projectRoot, "acceptance critic timeout", t.TempDir())
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}

	artifact := acceptanceCriticDeferredArtifact
	if filepath.Base(artifact) != artifact {
		t.Fatalf("deferral artifact must be a session-safe basename: %q", artifact)
	}
	_, err = store.WriteJSON(artifact, struct {
		Assurance graph.AssuranceLevel `json:"assurance"`
		Reason    string               `json:"reason"`
		NextGate  string               `json:"next_gate"`
	}{
		Assurance: graph.AssuranceA3,
		Reason:    "model-call-timeout",
		NextGate:  "harness-and-l2-outcome-critic",
	})
	if err != nil {
		t.Fatalf("WriteJSON deferred critic artifact: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(store.Dir, artifact))
	if err != nil {
		t.Fatalf("read deferred critic artifact: %v", err)
	}
	var receipt map[string]string
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatalf("decode deferred critic artifact: %v", err)
	}
	if receipt["next_gate"] != "harness-and-l2-outcome-critic" {
		t.Fatalf("next gate = %q", receipt["next_gate"])
	}
}

func TestDeferredAcceptanceCriticPreservesVerifierFrozenPlan(t *testing.T) {
	prepared := aipruntime.AcceptancePreparationResult{Plan: contract.AcceptancePlan{
		IntentID: "intent", Frozen: true, CommandID: "test",
	}}
	overlay := applyAcceptanceCriticPreparation(&prepared, aipruntime.HiddenOverlayPreparationResult{}, false)
	if !prepared.Plan.Frozen || prepared.Plan.IntentID != "intent" || overlay.SHA256 != "" {
		t.Fatalf("deferred critic changed verifier plan: plan=%+v overlay=%+v", prepared.Plan, overlay)
	}
}

func TestCompletedAcceptanceCriticReplacesPlanAndAddsOverlay(t *testing.T) {
	prepared := aipruntime.AcceptancePreparationResult{Plan: contract.AcceptancePlan{IntentID: "verifier", Frozen: true}}
	critic := aipruntime.HiddenOverlayPreparationResult{
		Plan:    contract.AcceptancePlan{IntentID: "critic", Frozen: true, HiddenOverlaySHA256: "overlay"},
		Overlay: aipruntime.FrozenHiddenOverlay{SHA256: "overlay"},
	}
	overlay := applyAcceptanceCriticPreparation(&prepared, critic, true)
	if prepared.Plan.IntentID != "critic" || prepared.Plan.HiddenOverlaySHA256 != "overlay" || overlay.SHA256 != "overlay" {
		t.Fatalf("completed critic preparation was not applied: plan=%+v overlay=%+v", prepared.Plan, overlay)
	}
}
