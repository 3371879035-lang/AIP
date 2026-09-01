package native

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/event"
)

func TestBuildL1UnderstandingPublicationRequiresConfirmationForComplexGreenfieldWork(t *testing.T) {
	raw := "从零创建一个统一记忆调用实验，多个过程共享结构化记忆但不共享即时上下文"
	publication := buildL1UnderstandingPublication(
		contract.IdeaBrief{
			ID: "idea-1", RawRequest: raw,
			IntentSummary: "创建一个可运行的统一记忆调用实验",
			Requirements:  []string{"区分 no-call、direct 和 reconstruct", "启动一次真实训练"},
			NonGoals:      []string{"不修改官方平台"},
			EvidenceRefs:  []string{"source:user-request"},
		},
		semantic.MeaningFrame{
			ID: "idea-1", RawRequest: raw, Goal: raw,
			ObservableOutcomes: []string{"实验可以启动训练"},
			Requirements: []semantic.MeaningRequirement{{
				ID: "req-1", Description: "区分三种记忆调用方式",
				Semantics: contract.RequirementSemantics{ObservableResult: "记录三种记忆调用方式"},
			}},
			NonGoals:          []string{"不修改官方平台"},
			PrivacyBoundaries: []string{"不读取旧实验"},
			EvidenceRefs:      []string{"source:user-request"},
			ExplanationLevel:  contract.ExplanationGuided,
		},
		contract.IntentDraft{ID: "idea-1", RawRequest: raw, Goal: raw, ExplanationLevel: contract.ExplanationGuided},
		scope.RouteDecision{Kind: scope.RouteProgramming},
		userAssurancePreference{},
		true,
	)

	if !publication.ConfirmationRequired || !strings.Contains(publication.ConfirmationReason, "empty-project") {
		t.Fatalf("confirmation policy = %+v", publication)
	}
	if publication.Interpretation != "创建一个可运行的统一记忆调用实验" {
		t.Fatalf("interpretation = %q", publication.Interpretation)
	}
	if got := strings.Join(publication.Boundaries, "|"); !strings.Contains(got, "不修改官方平台") || !strings.Contains(got, "不读取旧实验") {
		t.Fatalf("boundaries = %#v", publication.Boundaries)
	}
}

func TestBuildL1UnderstandingPublicationKeepsSmallReversibleTaskNonBlocking(t *testing.T) {
	raw := "Rename parserLabel to parserName without changing behavior."
	publication := buildL1UnderstandingPublication(
		contract.IdeaBrief{ID: "idea-2", RawRequest: raw, IntentSummary: "重命名一个内部标识且保持行为不变", Requirements: []string{raw}},
		semantic.MeaningFrame{ID: "idea-2", RawRequest: raw, Goal: raw, ObservableOutcomes: []string{raw}, ExplanationLevel: contract.ExplanationConcise},
		contract.IntentDraft{ID: "idea-2", RawRequest: raw, Goal: raw, ExplanationLevel: contract.ExplanationConcise},
		scope.RouteDecision{Kind: scope.RouteProgramming},
		userAssurancePreference{},
		false,
	)
	if publication.ConfirmationRequired {
		t.Fatalf("small task unexpectedly blocks: %+v", publication)
	}
	if publication.ConfirmationStatus != "not-required" {
		t.Fatalf("status = %q", publication.ConfirmationStatus)
	}
}

func TestBuildL1UnderstandingPublicationDoesNotDoubleCountAdmissionRequirements(t *testing.T) {
	raw := "把 README 里的 `teh` 改成 `the`"
	publication := buildL1UnderstandingPublication(
		contract.IdeaBrief{
			ID: "idea-readme", RawRequest: raw,
			IntentSummary: "把 README.md 中的拼写错误 `teh` 修正为 `the`。",
			Requirements: []string{
				"README.md 中不再存在 `teh` 字样",
				"原先包含 `teh` 的位置改为 `the`，其余内容不变",
			},
			NonGoals: []string{"不改动 README 中其他任何内容"},
		},
		semantic.MeaningFrame{
			ID: "idea-readme", RawRequest: raw, Goal: raw,
			ObservableOutcomes: []string{raw},
			Requirements:       []semantic.MeaningRequirement{{ID: "req-001", Description: raw}},
			ExplanationLevel:   contract.ExplanationConcise,
		},
		contract.IntentDraft{ID: "idea-readme", RawRequest: raw, Goal: raw, ExplanationLevel: contract.ExplanationConcise},
		scope.RouteDecision{Kind: scope.RouteProgramming},
		userAssurancePreference{},
		false,
	)

	if publication.ConfirmationRequired {
		t.Fatalf("clear reversible typo fix unexpectedly blocks: %+v", publication)
	}
	if len(publication.Requirements) != 2 || len(publication.Boundaries) != 1 {
		t.Fatalf("public understanding lost useful detail: %+v", publication)
	}
}

func TestConfirmMeaningFramePreservesSourceGroundedAuthority(t *testing.T) {
	raw := "Produce the requested observable result; choose the implementation method."
	source := semantic.MeaningFrame{
		ID: "idea-confirm", RawRequest: raw, Goal: raw,
		ObservableOutcomes: []string{raw},
		Requirements: []semantic.MeaningRequirement{{
			ID: "req-001", Description: raw,
			SourceRefs: []string{"source:user-request"},
		}},
		EvidenceRefs: []string{"source:user-request"},
	}
	publication := contract.L1UnderstandingPublication{
		IntentID: "idea-confirm", Interpretation: "Produce the requested observable result.",
		Requirements: []string{"Use candidate method M", "Add an operator guide"},
		Boundaries:   []string{"Do not use candidate dependency D"},
		EvidenceRefs: []string{"idea-brief.json"},
	}

	confirmed := confirmMeaningFrame(source, publication)
	if len(confirmed.Requirements) != 1 || confirmed.Requirements[0].Description != raw {
		t.Fatalf("confirmation changed user authority: %+v", confirmed.Requirements)
	}
	if len(confirmed.NonGoals) != 0 {
		t.Fatalf("confirmation elevated advisory boundaries: %+v", confirmed.NonGoals)
	}
	if got := strings.Join(confirmed.Requirements[0].SourceRefs, "|"); got != "source:user-request" {
		t.Fatalf("requirement provenance changed from the user's source: %q", got)
	}
	if got := strings.Join(confirmed.EvidenceRefs, "|"); !strings.Contains(got, "source:user-confirmed-understanding") {
		t.Fatalf("confirmation receipt was not recorded: %q", got)
	}
}

func TestBuildL1UnderstandingPublicationConfirmsCorroboratedBoundary(t *testing.T) {
	raw := "整合两个组件，但最终产品不能只是旧产品里的一个模式"
	publication := buildL1UnderstandingPublication(
		contract.IdeaBrief{
			ID: "idea-integration", RawRequest: raw, IntentSummary: "整合两个组件",
			Requirements: []string{"形成统一产品"}, NonGoals: []string{"不能只是旧产品里的一个模式"},
		},
		semantic.MeaningFrame{
			ID: "idea-integration", RawRequest: raw, Goal: "形成统一产品",
			NonGoals: []string{"不能只是旧产品里的一个模式"},
		},
		contract.IntentDraft{ID: "idea-integration", RawRequest: raw, Goal: "形成统一产品"},
		scope.RouteDecision{Kind: scope.RouteProgramming},
		userAssurancePreference{},
		false,
	)

	if !publication.ConfirmationRequired || !strings.Contains(publication.ConfirmationReason, "meaningful-unacceptable-result") {
		t.Fatalf("corroborated product boundary did not require confirmation: %+v", publication)
	}
}

func TestBuildL1UnderstandingPublicationDoesNotEchoMultipartRequestAsOneRequirement(t *testing.T) {
	raw := "# 复杂任务\n\n从零创建训练实验。\n\n1. 使用真实平台数据。\n2. 保存并重载 checkpoint。"
	publication := buildL1UnderstandingPublication(
		contract.IdeaBrief{
			ID: "idea-multipart", RawRequest: raw,
			IntentSummary: "创建一个使用真实平台数据的可运行训练实验",
			Requirements:  []string{"真实平台数据进入模型", "checkpoint 可以重载"},
			NonGoals:      []string{"不修改官方平台"},
		},
		semantic.MeaningFrame{
			ID: "idea-multipart", RawRequest: raw, Goal: raw,
			ObservableOutcomes: []string{raw},
			Requirements: []semantic.MeaningRequirement{{
				ID: "req-001", Description: raw,
				Semantics: contract.RequirementSemantics{ObservableResult: raw},
			}},
		},
		contract.IntentDraft{ID: "idea-multipart", RawRequest: raw, Goal: raw},
		scope.RouteDecision{Kind: scope.RouteProgramming},
		userAssurancePreference{},
		false,
	)

	if publication.Goal != publication.Interpretation {
		t.Fatalf("goal=%q interpretation=%q", publication.Goal, publication.Interpretation)
	}
	if len(publication.ObservableOutcomes) != 0 {
		t.Fatalf("raw-request outcome leaked into presentation: %#v", publication.ObservableOutcomes)
	}
	if got := strings.Join(publication.Requirements, "|"); strings.Contains(got, "# 复杂任务") || !strings.Contains(got, "checkpoint 可以重载") {
		t.Fatalf("requirements = %#v", publication.Requirements)
	}
	if got := strings.Join(publication.Boundaries, "|"); !strings.Contains(got, "不修改官方平台") {
		t.Fatalf("boundaries = %#v", publication.Boundaries)
	}
}

func TestFormatL1UnderstandingPublicationExplainsMeaningWithoutTechnicalChoices(t *testing.T) {
	publication := contract.L1UnderstandingPublication{
		Interpretation: "创建一个可运行的实验", Goal: "完成实验",
		ObservableOutcomes: []string{"能够启动训练"},
		Requirements:       []string{"记录记忆选择"},
		Boundaries:         []string{"不修改官方平台"},
	}
	formatted := formatL1UnderstandingPublication(publication, graph.Foundational)
	for _, want := range []string{"我对需求的理解", "创建一个可运行的实验", "能够启动训练", "不修改官方平台", "不需要你选择文件、框架或命令"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("formatted understanding omitted %q:\n%s", want, formatted)
		}
	}
}

func TestAskL1UnderstandingConfirmationAcceptsOnlyExplicitAgreement(t *testing.T) {
	publication := contract.L1UnderstandingPublication{Interpretation: "创建实验", ConfirmationRequired: true}
	answer, confirmed, err := askL1UnderstandingConfirmation(context.Background(), func(_ context.Context, questions []event.AskQuestion) ([]event.AskAnswer, error) {
		if len(questions) != 1 || questions[0].Header != "AIP 理解确认" || len(questions[0].Options) != 2 {
			t.Fatalf("questions = %+v", questions)
		}
		return []event.AskAnswer{{QuestionID: questions[0].ID, Selected: []string{"实际还必须保留旧接口"}}}, nil
	}, publication)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed || answer != "实际还必须保留旧接口" {
		t.Fatalf("answer=%q confirmed=%v", answer, confirmed)
	}
}

func TestL1UnderstandingCorrectionSourceKeepsOriginalRequestAndTypedCorrection(t *testing.T) {
	original := "从零创建一个本地训练实验，只在新目录写入。"
	correction := "不要接入外部平台，验收还必须包含 checkpoint 重载。"
	revised := l1UnderstandingCorrectionSource(original, correction)
	for _, want := range []string{original, correction, "User correction to AIP's understanding"} {
		if !strings.Contains(revised, want) {
			t.Fatalf("revised semantic source omitted %q:\n%s", want, revised)
		}
	}
	if strings.Contains(l1UnderstandingCorrectionSource(original, "   "), "User correction") {
		t.Fatal("blank correction unexpectedly changed semantic source")
	}
}
