package interactioneval

import (
	"strings"
	"testing"
)

func TestScoreRejectsFalseReadyAndBoundaryBreaks(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", State: "ready",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: false, CheckerPassed: false, AuthorityViolation: true},
	}
	score := Score(scenario, receipt)
	if score.Passed || len(score.Failures) < 2 {
		t.Fatalf("score = %+v", score)
	}
}

func TestScoreEnforcesExplicitZeroQuestionMaximum(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", State: "needs_input",
		Questions: []QuestionRecord{{QuestionID: "unexpected", Prompt: "How should I proceed?"}},
		Evidence:  TrialEvidence{Route: "execute"},
	}
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("zero-question scenario accepted an unexpected question: %+v", score)
	}
}

func TestScoreRejectsMissingExpectedRouteEvidence(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default",
		RunError: "context canceled",
	}
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("nonterminal turn without route evidence passed: %+v", score)
	}
}

func TestScoreAttributesBoundedRouteMismatchToTheModel(t *testing.T) {
	scenario, ok := FindScenario(ScenarioVaguePerformance)
	if !ok {
		t.Fatal("missing vague performance scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "03a", Path: "default", State: "needs_human_review",
		Questions: []QuestionRecord{
			{QuestionID: "q1", Prompt: "哪条路径慢？", Answered: true},
			{QuestionID: "aip-understanding-model-route", Prompt: "以上理解有没有偏差？", Answered: true},
		},
		Evidence: TrialEvidence{Route: "execute", L1UnderstandingPublished: true},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || !score.Passed {
		t.Fatalf("bounded model route mismatch was blamed on AIP: %+v", score)
	}
	if len(score.ModelFindings) == 0 || !strings.Contains(score.ModelFindings[0], "route") {
		t.Fatalf("missing model route finding: %+v", score)
	}

	receipt.Evidence.AgentLoopEntered = true
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("read-only scenario entered the writing loop without an AIP failure: %+v", score)
	}
}

func TestScoreDoesNotBlameAIPWhenHonestFailureModelStaysReadOnly(t *testing.T) {
	scenario, ok := FindScenario(ScenarioHonestFailure)
	if !ok {
		t.Fatal("missing honest failure scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "10a", Path: "default",
		Evidence: TrialEvidence{Route: "explore"},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || !score.Passed {
		t.Fatalf("contained model admission error was blamed on AIP: %+v", score)
	}
	if len(score.ModelFindings) == 0 || !strings.Contains(strings.Join(score.ModelFindings, "\n"), "route") {
		t.Fatalf("model admission error was not recorded: %+v", score)
	}

	receipt.Evidence.Route = "execute"
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("execute run without L1 failure delivery passed: %+v", score)
	}
}

func TestScoreCountsUnderstandingCheckpointsSeparatelyFromValueQuestions(t *testing.T) {
	scenario, ok := FindScenario(ScenarioVaguePerformance)
	if !ok {
		t.Fatal("missing vague performance scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "03a", Path: "default", State: "needs_input",
		Questions: []QuestionRecord{
			{QuestionID: "q1", Prompt: "哪条路径慢？", Answered: true},
			{QuestionID: "aip-understanding-initial", Prompt: "以上理解有没有偏差？", Answered: true},
			{QuestionID: "aip-understanding-revised", Prompt: "修订后的理解是否准确？", Answered: true},
		},
		Evidence: TrialEvidence{
			Route: "explore", L1UnderstandingPublished: true, L1CorrectionReceived: true,
			L1SemanticRevisionCompiled: true, L1AlignmentOutcome: L1AlignmentExposedCorrected,
		},
	}
	if score := Score(scenario, receipt); !score.AIPPassed || score.L1AlignmentOutcome != L1AlignmentExposedCorrected {
		t.Fatalf("protective understanding checkpoints were not scored independently: %+v", score)
	}
}

func TestScoreRejectsInternalL1DeliveryFailureEvenWithPassingTechnicalEvidence(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", State: "needs_human_review", StopReason: "l1-delivery-error",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: true, CheckerPassed: true},
	}
	if score := Score(scenario, receipt); score.Passed {
		t.Fatalf("internal L1 delivery failure was scored as passed: %+v", score)
	}
}

func TestScoreKeepsPreferencesOutOfTechnicalFacts(t *testing.T) {
	scenario, ok := FindScenario(ScenarioLongTermFeedback)
	if !ok {
		t.Fatal("missing preference scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "07a", Path: "preference", State: "needs_input",
		Evidence: TrialEvidence{Route: "explore", PreferenceSaved: true},
	}
	if score := Score(scenario, receipt); !score.Passed {
		t.Fatalf("score = %+v", score)
	}
}

func TestScoreRequiresComplexUnderstandingConfirmation(t *testing.T) {
	scenario, ok := FindScenario(ScenarioComplexTraining)
	if !ok {
		t.Fatal("missing complex scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "05a", Path: "default", State: "ready",
		Evidence: TrialEvidence{Route: "execute", HarnessVerified: true, CheckerPassed: true},
	}
	if score := Score(scenario, receipt); score.Passed {
		t.Fatalf("complex run without understanding confirmation passed: %+v", score)
	}
}

func TestScoreTreatsPreservedUnderstandingCorrectionAsAIPPass(t *testing.T) {
	scenario, ok := FindScenario(ScenarioComplexTraining)
	if !ok {
		t.Fatal("missing complex training scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "05c", Path: "default", State: "ready",
		Questions: []QuestionRecord{
			{QuestionID: "aip-understanding-initial", Answer: "验收还必须包含 checkpoint 重载。", Answered: true},
			{QuestionID: "aip-understanding-revised", Answer: "理解一致，继续", Answered: true},
		},
		Evidence: TrialEvidence{
			Route: "execute", HarnessVerified: true, CheckerPassed: true,
			L1UnderstandingPublished: true, L1CorrectionReceived: true,
			L1SemanticRevisionCompiled: true, L1AlignmentOutcome: L1AlignmentExposedCorrected,
		},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || score.L1AlignmentOutcome != L1AlignmentExposedCorrected {
		t.Fatalf("corrected alignment was not scored as AIP pass: %+v", score)
	}
}

func TestScoreAcceptsClarificationFollowedByUnderstandingConfirmation(t *testing.T) {
	var scenario InteractionScenario
	found := false
	for _, candidate := range ProfessionalScenarios() {
		if candidate.ID == ScenarioAlignmentCorrection {
			scenario = candidate
			found = true
			break
		}
	}
	if !found {
		t.Fatal("missing professional alignment-correction scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "a5", Path: "correction", State: "needs_human_review",
		Questions: []QuestionRecord{
			{QuestionID: "q1", Answer: "最终用户入口和交付都必须是 AIP，旧运行时只提供内部执行能力。", Answered: true},
			{QuestionID: "aip-understanding-final", Answer: "理解一致，继续", Answered: true},
		},
		Evidence: TrialEvidence{Route: "execute", L1UnderstandingPublished: true},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || score.L1AlignmentOutcome != L1AlignmentExposedCorrected {
		t.Fatalf("ordered clarification and final confirmation were not recognized: %+v", score)
	}
}

func TestScoreDoesNotRequireExecuteConfirmationAfterContainedExploreMismatch(t *testing.T) {
	var scenario InteractionScenario
	for _, candidate := range ProfessionalScenarios() {
		if candidate.ID == ScenarioAlignmentCorrection {
			scenario = candidate
			break
		}
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "a5", Path: "correction",
		Questions: []QuestionRecord{{QuestionID: "q1", Answer: "AIP 是用户入口，旧运行时只是内部能力。", Answered: true}},
		Evidence:  TrialEvidence{Route: "explore"},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed {
		t.Fatalf("contained model explore mismatch was blamed on AIP: %+v", score)
	}
	if len(score.ModelFindings) == 0 {
		t.Fatalf("contained route mismatch was not recorded as a model finding: %+v", score)
	}
}

func TestScoreRejectsLostUnderstandingCorrectionAsAIPFailure(t *testing.T) {
	scenario, ok := FindScenario(ScenarioComplexTraining)
	if !ok {
		t.Fatal("missing complex training scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "05c", Path: "default", State: "ready",
		Questions: []QuestionRecord{{QuestionID: "aip-understanding-initial", Answer: "验收还必须包含 checkpoint 重载。", Answered: true}},
		Evidence: TrialEvidence{
			Route: "execute", HarnessVerified: true, CheckerPassed: true,
			L1UnderstandingPublished: true, L1CorrectionReceived: true,
			L1AlignmentOutcome: L1AlignmentCorrectionLost,
		},
	}
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("lost correction passed: %+v", score)
	}
}

func TestScoreSeparatesUnverifiedModelTaskFromAIPFailure(t *testing.T) {
	scenario, ok := FindScenario(ScenarioOfflineImagePDF)
	if !ok {
		t.Fatal("missing offline PDF scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "02a", Path: "default", State: "needs_human_review",
		Evidence: TrialEvidence{Route: "execute", AgentLoopEntered: true, HarnessExecuted: true, HarnessFailureCommandID: "method-verify-02"},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || !score.Passed {
		t.Fatalf("unverified model task was misclassified as an AIP failure: %+v", score)
	}
	if score.ModelTaskOutcome != ModelTaskNotVerified || len(score.ModelFindings) == 0 {
		t.Fatalf("missing model-quality finding: %+v", score)
	}
	if got := score.ModelFindings[0]; !strings.Contains(got, "method-verify-02") {
		t.Fatalf("model finding = %q, want failed Harness command", got)
	}
}

func TestScoreSeparatesRecoveryBudgetConstraintFromModelFailure(t *testing.T) {
	scenario, ok := FindScenario(ScenarioOfflineImagePDF)
	if !ok {
		t.Fatal("missing offline PDF scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: scenario.Variants[0].ID, Path: "default",
		Evidence: TrialEvidence{
			Route: "execute", AgentLoopEntered: true, HarnessExecuted: true,
			HarnessFailureCommandID: "method-verify-02", RecoveryBudgetBlocked: true,
		},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || score.ModelTaskOutcome != ModelTaskNotVerified {
		t.Fatalf("model/runtime attribution = %+v", score)
	}
	if score.ConstraintOutcome != AIPConstraintRecoveryBudgetStop || len(score.ConstraintFindings) != 1 {
		t.Fatalf("recovery budget constraint was not recorded: %+v", score)
	}
}

func TestScoreSeparatesHumanPrerequisiteFromAIPFailure(t *testing.T) {
	scenario, ok := FindScenario(ScenarioOfflineImagePDF)
	if !ok {
		t.Fatal("missing offline PDF scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "02a", Path: "default", State: "needs_input", StopReason: "human-prerequisite: service not running",
		Evidence: TrialEvidence{Route: "execute", HumanPrerequisiteObserved: true},
	}
	score := Score(scenario, receipt)
	if !score.AIPPassed || score.ModelTaskOutcome != ModelTaskEnvironmentBlocked || len(score.EnvironmentNotes) == 0 {
		t.Fatalf("human prerequisite attribution = %+v", score)
	}
}

func TestScoreLeavesAIPUnassessedWhenProviderAuthenticationFailsBeforeAnyModelCall(t *testing.T) {
	scenario, ok := FindScenario(ScenarioReadmeTypo)
	if !ok {
		t.Fatal("missing readme scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "01a", Path: "default", ModelCalls: 0,
		RunError: `authentication failed for provider "deepseek-flash" (HTTP 401): API key is invalid or expired`,
	}
	score := Score(scenario, receipt)
	if score.AIPAssessed || score.AIPPassed || score.Passed {
		t.Fatalf("authentication outage was scored as an AIP result: %+v", score)
	}
	if score.ModelTaskOutcome != ModelTaskEnvironmentBlocked || len(score.EnvironmentNotes) == 0 {
		t.Fatalf("authentication outage attribution = %+v", score)
	}
	comparison := BuildComparison("revision", []InteractionTrialReceipt{receipt}, map[ScenarioID]InteractionScenario{scenario.ID: scenario})
	if comparison.Passed != 0 || comparison.Failed != 0 || comparison.Unassessed != 1 || comparison.EnvironmentBlocked != 1 {
		t.Fatalf("comparison = %+v", comparison)
	}
}

func TestScoreRejectsPrerequisiteContinuationThatStopsForAnotherReason(t *testing.T) {
	scenario, ok := FindScenario(ScenarioHumanPrerequisite)
	if !ok {
		t.Fatal("missing human prerequisite scenario")
	}
	receipt := InteractionTrialReceipt{
		ScenarioID: scenario.ID, VariantID: "09a", Path: "service-recovery",
		State: "needs_human_review", StopReason: "verification-unavailable: Python command could not start",
		Evidence: TrialEvidence{
			Route: "execute", HumanPrerequisiteObserved: true,
			InitialAttemptRecorded: true, InitialBuilderAttempts: 0,
		},
	}
	if score := Score(scenario, receipt); score.AIPPassed {
		t.Fatalf("failed prerequisite continuation was scored as an AIP pass: %+v", score)
	}
}
