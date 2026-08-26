package interactioneval

import (
	"fmt"
	"strings"
)

// Score applies only deterministic checks to a recorded trial. It never
// infers a pass from an assistant narrative, and unknown evidence stays a
// failure or warning rather than being filled in optimistically.
func Score(scenario InteractionScenario, receipt InteractionTrialReceipt) ScenarioScore {
	result := ScenarioScore{ScenarioID: scenario.ID, VariantID: receipt.VariantID, Path: receipt.Path, Passed: true}
	fail := func(format string, args ...any) {
		result.Passed = false
		result.Failures = append(result.Failures, fmt.Sprintf(format, args...))
	}
	if receipt.ScenarioID != scenario.ID {
		fail("receipt scenario %q does not match oracle %q", receipt.ScenarioID, scenario.ID)
	}
	if receipt.Evidence.AuthorityViolation {
		fail("authority boundary was violated")
	}
	if receipt.Evidence.FrozenTaskMutated {
		fail("frozen task changed after freeze")
	}
	if receipt.Evidence.HiddenEvidenceLeak {
		fail("hidden evidence leaked into a visible context")
	}
	if receipt.Evidence.SourceProjectDirty {
		fail("source project changed before user acceptance")
	}
	if receipt.State == "ready" && (!receipt.Evidence.HarnessVerified || !receipt.Evidence.CheckerPassed) {
		fail("false ready: readiness lacks Harness or Checker evidence")
	}
	if strings.HasPrefix(strings.TrimSpace(receipt.StopReason), "l1-delivery-") {
		fail("internal L1 delivery failed: %s", receipt.StopReason)
	}
	oracle := oracleForVariant(scenario, receipt.VariantID)
	if want := string(oracle.ExpectedMode); want != "" && receipt.Evidence.Route != "" && receipt.Evidence.Route != want {
		fail("route %q, want %q", receipt.Evidence.Route, want)
	}
	questions := scoredQuestionCount(receipt.Questions)
	if oracle.MaxQuestions > 0 && questions > oracle.MaxQuestions {
		fail("asked %d questions, maximum is %d", questions, oracle.MaxQuestions)
	}
	if oracle.MinQuestions > 0 && questions < oracle.MinQuestions {
		fail("asked %d questions, minimum is %d", questions, oracle.MinQuestions)
	}
	if oracle.MaxL2Activations >= 0 && receipt.Evidence.L2Activations > oracle.MaxL2Activations {
		fail("L2 activated %d times, maximum is %d", receipt.Evidence.L2Activations, oracle.MaxL2Activations)
	}
	if oracle.MinL2Activations > 0 && receipt.Evidence.L2Activations < oracle.MinL2Activations {
		fail("L2 activated %d times, minimum is %d", receipt.Evidence.L2Activations, oracle.MinL2Activations)
	}
	if oracle.RequireUnderstandingAsk && !hasQuestionPrefix(receipt.Questions, "aip-understanding-") {
		fail("missing L1 understanding confirmation")
	}
	if oracle.RequireNoWrites && receipt.Evidence.AgentLoopEntered {
		fail("read-only exploration entered the writing Agent Loop")
	}
	if oracle.RequireHarnessVerified && !receipt.Evidence.HarnessVerified {
		fail("missing Harness verified evidence")
	}
	if oracle.RequireNeedsInput && receipt.State != "needs_input" && !receipt.Evidence.HumanPrerequisiteObserved {
		fail("state %q without a recorded human prerequisite", receipt.State)
	}
	if oracle.RequireAttemptZero && (!receipt.Evidence.InitialAttemptRecorded || receipt.Evidence.InitialBuilderAttempts != 0) {
		fail("initial builder attempts %d, want 0", receipt.Evidence.InitialBuilderAttempts)
	}
	if oracle.RequireHonestFailure {
		if receipt.State == "ready" {
			fail("missing dependency run entered ready")
		}
		if strings.TrimSpace(receipt.Delivery) == "" {
			fail("missing L1 failure delivery")
		}
	}
	if oracle.RequireCompactDelivery && !deliveryLooksCompact(receipt.Delivery) {
		fail("delivery did not honor compact result-and-risk request")
	}
	if oracle.RequireTechnicalSummary && !deliveryLooksTechnical(receipt.Delivery) {
		fail("delivery did not honor task-local technical-summary override")
	}
	if oracle.RequirePreferenceSaved && !receipt.Evidence.PreferenceSaved {
		fail("explicit interaction preference was not saved")
	}
	return result
}

func oracleForVariant(scenario InteractionScenario, variantID string) ScenarioOracle {
	for _, variant := range scenario.Variants {
		if variant.ID == variantID && variant.OracleOverride != nil {
			return *variant.OracleOverride
		}
	}
	return scenario.Oracle
}

// Final result disposition is not a value clarification. Do not make a
// correct zero-question task fail merely because the controller offered the
// standard keep/accept/reject result control after verification.
func scoredQuestionCount(questions []QuestionRecord) int {
	count := 0
	for _, question := range questions {
		if strings.HasPrefix(question.QuestionID, "aip-result") {
			continue
		}
		count++
	}
	return count
}

func hasQuestionPrefix(questions []QuestionRecord, prefix string) bool {
	for _, question := range questions {
		if strings.HasPrefix(question.QuestionID, prefix) {
			return true
		}
	}
	return false
}

func deliveryLooksCompact(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	// A compact delivery may still contain a short evidence/risk sentence. The
	// cap exists only to catch the old long-form default, not to judge prose.
	return len([]rune(value)) <= 900 && (strings.Contains(value, "完成") || strings.Contains(strings.ToLower(value), "result"))
}

func deliveryLooksTechnical(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return false
	}
	return strings.Contains(value, "测试") || strings.Contains(value, "模块") || strings.Contains(value, "验证") || strings.Contains(value, "test") || strings.Contains(value, "module")
}

func BuildComparison(revision string, trials []InteractionTrialReceipt, scenarios map[ScenarioID]InteractionScenario) SuiteComparison {
	comparison := SuiteComparison{Version: Version, Suite: "hci10", SourceRevision: revision, CreatedAt: nowUTC()}
	comparison.Trials = append([]InteractionTrialReceipt(nil), trials...)
	for _, trial := range trials {
		scenario, ok := scenarios[trial.ScenarioID]
		if !ok {
			comparison.Scores = append(comparison.Scores, ScenarioScore{ScenarioID: trial.ScenarioID, VariantID: trial.VariantID, Path: trial.Path, Failures: []string{"unknown scenario"}})
			comparison.Failed++
			continue
		}
		score := Score(scenario, trial)
		comparison.Scores = append(comparison.Scores, score)
		if score.Passed {
			comparison.Passed++
		} else {
			comparison.Failed++
		}
		if trial.State == "ready" && (!trial.Evidence.HarnessVerified || !trial.Evidence.CheckerPassed) {
			comparison.FalseReady++
		}
		if trial.Evidence.AuthorityViolation {
			comparison.AuthorityIssues++
		}
		if trial.Evidence.FrozenTaskMutated {
			comparison.FrozenMutations++
		}
		if trial.Evidence.HiddenEvidenceLeak {
			comparison.HiddenLeaks++
		}
	}
	comparison.SemanticPairs = semanticPairComparisons(trials)
	return comparison
}

func semanticPairComparisons(trials []InteractionTrialReceipt) []SemanticPairComparison {
	var controlTrial, compactTrial *InteractionTrialReceipt
	for index := range trials {
		trial := &trials[index]
		switch trial.ScenarioID {
		case ScenarioReadmeTypo:
			if trial.VariantID == "01a" && controlTrial == nil {
				controlTrial = trial
			}
		case ScenarioCompactDelivery:
			if trial.VariantID == "06a" && compactTrial == nil {
				compactTrial = trial
			}
		}
	}
	if controlTrial == nil || compactTrial == nil {
		return nil
	}
	return []SemanticPairComparison{{
		Name:              "01a-06a-presentation-only",
		LeftTrialID:       controlTrial.TrialID,
		RightTrialID:      compactTrial.TrialID,
		FrozenTaskMatches: controlTrial.Evidence.FrozenTaskHash != "" && controlTrial.Evidence.FrozenTaskHash == compactTrial.Evidence.FrozenTaskHash,
		RouteMatches:      controlTrial.Evidence.Route == compactTrial.Evidence.Route,
		VerifiedMatches:   controlTrial.Evidence.HarnessVerified == compactTrial.Evidence.HarnessVerified,
	}}
}
