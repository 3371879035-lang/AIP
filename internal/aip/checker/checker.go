// Package checker defines the independent correctness-review boundary.
package checker

import (
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/observation"
)

type Input struct {
	CheckerSessionID string
	CallID           string
	Phase            string
	Brief            contract.IdeaBrief
	Intent           contract.IntentDraft
	Acceptance       contract.AcceptanceBundle
	Program          contract.Program
	Scope            contract.ScopeProposal
	Assertions       contract.AssertionBundle
	CanonicalDiff    string
	BaselineOutput   string
	TestOutput       string
	EvidenceRefs     []string
	Observations     []observation.Receipt
}

type Decision string

const (
	DecisionPass        Decision = "pass"
	DecisionRepair      Decision = "repair"
	DecisionHumanReview Decision = "needs_human_review"
)

func Freeze(program contract.Program, scope contract.ScopeProposal, hiddenOverlaySHA256 string) (contract.AssertionBundle, error) {
	programHash, err := contract.SHA256(contract.NormalizeProgram(program))
	if err != nil {
		return contract.AssertionBundle{}, err
	}
	scopeHash, err := contract.SHA256(contract.NormalizeScope(scope))
	if err != nil {
		return contract.AssertionBundle{}, err
	}
	return contract.AssertionBundle{
		Version:       contract.Version,
		ProgramSHA256: programHash,
		ScopeSHA256:   scopeHash,
		Assertions:    append([]contract.Assertion{}, program.Assertions...),
		HiddenOverlay: strings.TrimSpace(hiddenOverlaySHA256),
		Frozen:        true,
	}, nil
}

func ValidateInput(input Input, workerSessionID string) error {
	if input.Phase == "" {
		input.Phase = "postcheck"
	}
	if strings.TrimSpace(input.CheckerSessionID) == "" || strings.TrimSpace(input.CallID) == "" {
		return errors.New("checker session and call id are required")
	}
	if input.CheckerSessionID == workerSessionID {
		return errors.New("checker must use an independent session")
	}
	if input.Phase != "precheck" && input.Phase != "postcheck" {
		return fmt.Errorf("unsupported checker phase %q", input.Phase)
	}
	if !input.Assertions.Frozen {
		return errors.New("checker requires frozen assertions")
	}
	programHash, err := contract.SHA256(contract.NormalizeProgram(input.Program))
	if err != nil {
		return err
	}
	if programHash != input.Assertions.ProgramSHA256 {
		return errors.New("program changed after assertions were frozen")
	}
	if strings.TrimSpace(input.Intent.ID) != "" || strings.TrimSpace(input.Acceptance.IntentID) != "" {
		if input.Acceptance.IntentSHA256 == "" {
			return errors.New("checker requires acceptance intent hash")
		}
		intentHash, err := contract.SHA256(contract.NormalizeIntentDraft(input.Intent))
		if err != nil {
			return err
		}
		if intentHash != input.Acceptance.IntentSHA256 {
			return errors.New("intent changed after acceptance was frozen")
		}
		if input.Acceptance.ScopeSHA256 != input.Assertions.ScopeSHA256 {
			return errors.New("acceptance scope does not match frozen assertions")
		}
		if readiness := intent.CheckReadiness(input.Intent, input.Acceptance); !readiness.Ready {
			return fmt.Errorf("acceptance is not ready: %s", strings.Join(readiness.BlockingReasons, "; "))
		}
	}
	if input.Phase == "precheck" && (strings.TrimSpace(input.CanonicalDiff) != "" || strings.TrimSpace(input.TestOutput) != "" || len(input.Observations) != 0) {
		return errors.New("precheck cannot receive implementation diff or post-run test output")
	}
	return nil
}

// ValidateResult binds a Checker response to the exact request that produced
// it. A plausible verdict is not evidence when the response crosses session,
// call, phase, or protocol boundaries.
func ValidateResult(input Input, result contract.CheckResult, workerSessionID string) error {
	if result.Version != contract.Version {
		return fmt.Errorf("checker result version %q does not match %q", result.Version, contract.Version)
	}
	if strings.TrimSpace(result.SessionID) == "" || result.SessionID != input.CheckerSessionID {
		return errors.New("checker result session does not match request")
	}
	if result.SessionID == workerSessionID {
		return errors.New("checker result reused the worker session")
	}
	if strings.TrimSpace(result.CallID) == "" || result.CallID != input.CallID {
		return errors.New("checker result call id does not match request")
	}
	if result.Phase != input.Phase {
		return fmt.Errorf("checker result phase %q does not match request phase %q", result.Phase, input.Phase)
	}
	switch result.Verdict {
	case "pass", "repair", "needs_human_review", "blocked":
		return nil
	default:
		return fmt.Errorf("unsupported checker verdict %q", result.Verdict)
	}
}

func Decide(findings []contract.CheckFinding) Decision {
	if len(findings) == 0 {
		return DecisionPass
	}
	for _, finding := range findings {
		if !finding.Reproducible {
			return DecisionHumanReview
		}
	}
	return DecisionRepair
}

func BuildPrompt(input Input) string {
	intentSummary := input.Brief.IntentSummary
	if strings.TrimSpace(input.Intent.Goal) != "" {
		intentSummary = input.Intent.Goal
	}
	if input.Phase == "precheck" {
		return fmt.Sprintf(`You are the independent AIP Checker performing the pre-implementation review.
Review only the confirmed intent, confirmed requirements, and frozen acceptance criteria below.
Decide whether they are sufficient and executable before Builder starts.
Do not propose implementation, expand scope, or modify the workspace.
Acceptance criteria may refine the confirmed requirements, but must not redefine or narrow them.

Intent:
%s

Confirmed requirements:
%s

Frozen acceptance criteria:
%s

Baseline verification output:
%s
`, intentSummary, formatIntentRequirements(input.Intent), formatAcceptance(input.Acceptance, input.Assertions), input.BaselineOutput)
	}
	observationEvidence, _ := contract.CanonicalJSON(input.Observations)
	return fmt.Sprintf(`You are the independent AIP Checker.
Review only the confirmed intent, confirmed requirements, frozen assertions, canonical diff, and harness test output below.
The evidence below is complete for this review. Do not call tools or inspect workspace files.
Do not infer success from worker prose and do not modify the workspace.
Acceptance criteria may refine the confirmed requirements, but must not redefine or narrow them. Pass only when the diff and evidence satisfy every confirmed requirement at its user-visible surface.

Intent:
%s

Confirmed requirements:
%s

Frozen acceptance criteria:
%s

Canonical diff:
%s

Harness test output:
%s

Runtime observation receipts:
%s
`, intentSummary, formatIntentRequirements(input.Intent), formatAcceptance(input.Acceptance, input.Assertions), input.CanonicalDiff, input.TestOutput, string(observationEvidence))
}

func formatIntentRequirements(intent contract.IntentDraft) string {
	var out strings.Builder
	for _, requirement := range intent.Requirements {
		fmt.Fprintf(&out, "- %s: %s\n", requirement.ID, requirement.Description)
	}
	return out.String()
}

func formatAcceptance(acceptance contract.AcceptanceBundle, assertions contract.AssertionBundle) string {
	var out strings.Builder
	for _, behavior := range acceptance.BehaviorCases {
		fmt.Fprintf(&out, "- behavior %s [%s] requirements=%s: given %s; when %s; then %s\n", behavior.ID, behavior.Kind, strings.Join(behavior.RequirementIDs, ","), behavior.Given, behavior.When, behavior.Then)
	}
	if len(acceptance.Criteria) > 0 {
		for _, criterion := range acceptance.Criteria {
			fmt.Fprintf(&out, "- assertion %s [%s] requirements=%s: %s (expected: %s)\n", criterion.ID, criterion.Kind, strings.Join(criterion.RequirementIDs, ","), criterion.Description, criterion.Expected)
		}
		return out.String()
	}
	for _, assertion := range assertions.Assertions {
		fmt.Fprintf(&out, "- %s [%s]: %s\n", assertion.ID, assertion.Kind, assertion.Description)
	}
	return out.String()
}
