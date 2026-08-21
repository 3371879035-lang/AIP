package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/semantic"
)

type observationOutcome struct {
	PlanID       string                     `json:"plan_id"`
	Target       semantic.InteractionTarget `json:"target"`
	Status       observation.Status         `json:"status"`
	Passed       bool                       `json:"passed"`
	ManualReview bool                       `json:"manual_review"`
	StopReason   string                     `json:"stop_reason,omitempty"`
	Cases        []observationCaseOutcome   `json:"cases,omitempty"`
}

type observationCaseOutcome struct {
	CaseID       string                        `json:"case_id"`
	Actions      []observationActionOutcome    `json:"actions,omitempty"`
	Assertions   []observationAssertionOutcome `json:"assertions,omitempty"`
	Passed       bool                          `json:"passed"`
	ManualReview bool                          `json:"manual_review"`
	StopReason   string                        `json:"stop_reason,omitempty"`
}

type observationActionOutcome struct {
	ActionID string `json:"action_id"`
	Kind     string `json:"kind"`
	Passed   bool   `json:"passed"`
}

type observationAssertionOutcome struct {
	AssertionID string `json:"assertion_id"`
	Kind        string `json:"kind"`
	Passed      bool   `json:"passed"`
	Actual      string `json:"actual,omitempty"`
	Expected    string `json:"expected,omitempty"`
}

func observationOutcomeSHA256(receipts []observation.Receipt) (string, error) {
	outcomes := make([]observationOutcome, 0, len(receipts))
	for _, receipt := range receipts {
		outcomes = append(outcomes, observationOutcome{
			PlanID: receipt.PlanID, Target: receipt.Target, Status: receipt.Status,
			Passed: receipt.Passed, ManualReview: receipt.ManualReview,
			StopReason: receipt.StopReason, Cases: stableObservationCases(receipt.Cases),
		})
	}
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].PlanID < outcomes[j].PlanID })
	return contract.SHA256(outcomes)
}

func stableObservationCases(cases []observation.CaseReceipt) []observationCaseOutcome {
	outcomes := make([]observationCaseOutcome, 0, len(cases))
	for _, item := range cases {
		outcome := observationCaseOutcome{
			CaseID: item.CaseID, Passed: item.Passed, ManualReview: item.ManualReview, StopReason: item.StopReason,
		}
		for _, action := range item.Actions {
			outcome.Actions = append(outcome.Actions, observationActionOutcome{ActionID: action.ActionID, Kind: action.Kind, Passed: action.Passed})
		}
		for _, assertion := range item.Assertions {
			outcome.Assertions = append(outcome.Assertions, observationAssertionOutcome{
				AssertionID: assertion.AssertionID, Kind: assertion.Kind, Passed: assertion.Passed,
				Actual: assertion.Actual, Expected: assertion.Expected,
			})
		}
		sort.Slice(outcome.Actions, func(i, j int) bool { return outcome.Actions[i].ActionID < outcome.Actions[j].ActionID })
		sort.Slice(outcome.Assertions, func(i, j int) bool { return outcome.Assertions[i].AssertionID < outcome.Assertions[j].AssertionID })
		outcomes = append(outcomes, outcome)
	}
	sort.Slice(outcomes, func(i, j int) bool { return outcomes[i].CaseID < outcomes[j].CaseID })
	return outcomes
}

func validateObservationContract(request ExecutionRequest, scope contract.ScopeProposal) error {
	plans := request.TaskView.ObservationPlans
	if len(plans) == 0 {
		if len(request.TaskView.InteractionCases) != 0 {
			return fmt.Errorf("observation contract has cases without a frozen plan")
		}
		return nil
	}
	if strings.TrimSpace(request.ArtifactsDir) == "" {
		return fmt.Errorf("runtime observation requires an evidence directory")
	}
	if request.AcceptancePlan == nil {
		return fmt.Errorf("runtime observation requires a frozen acceptance plan")
	}
	trustedCommands := map[string]bool{}
	for _, id := range scope.CommandIDs {
		trustedCommands[id] = true
	}
	caseByPlan := map[string][]semantic.InteractionCase{}
	for _, interaction := range request.TaskView.InteractionCases {
		caseByPlan[interaction.PlanID] = append(caseByPlan[interaction.PlanID], interaction)
	}
	for index, plan := range plans {
		if !trustedCommands[plan.StartCommandID] {
			return fmt.Errorf("observation plan %q references untrusted command %q", plan.ID, plan.StartCommandID)
		}
		start, ok := request.ObservationStarts[plan.StartCommandID]
		if !ok || start.CommandID != plan.StartCommandID {
			return fmt.Errorf("observation plan %q has no trusted start specification", plan.ID)
		}
		observer := request.Observers[plan.Target]
		if observer == nil {
			return fmt.Errorf("observation target %q has no runtime observer", plan.Target)
		}
		observationRequest := observation.Request{
			WorkspaceRoot: request.Workspace.Root,
			ArtifactsDir:  filepath.Join(request.ArtifactsDir, "observation-preflight", fmt.Sprintf("plan-%02d", index+1)),
			Plan:          plan,
			Cases:         caseByPlan[plan.ID],
			Start:         start,
			ShowLive:      request.ObserveLive,
		}
		if err := observation.ValidateRequest(observationRequest); err != nil {
			return fmt.Errorf("observation plan %q is invalid: %w", plan.ID, err)
		}
	}
	return nil
}

func validateHiddenInteractionContract(request ExecutionRequest) error {
	if len(request.HiddenOverlay.InteractionCases) == 0 {
		return nil
	}
	if request.AcceptancePlan == nil {
		return fmt.Errorf("hidden runtime interactions require a frozen public acceptance plan")
	}
	publicIDs := map[string]bool{}
	for _, item := range request.AcceptancePlan.InteractionCases {
		publicIDs[item.ID] = true
	}
	hiddenByPlan := map[string][]string{}
	for _, item := range request.HiddenOverlay.InteractionCases {
		if publicIDs[item.ID] {
			return fmt.Errorf("hidden runtime interaction duplicates public case %q", item.ID)
		}
		hiddenByPlan[item.PlanID] = append(hiddenByPlan[item.PlanID], item.ID)
	}
	var hiddenPlans []contract.ObservationPlan
	for _, plan := range request.AcceptancePlan.ObservationPlans {
		ids := hiddenByPlan[plan.ID]
		if len(ids) == 0 {
			continue
		}
		plan.CaseIDs = ids
		hiddenPlans = append(hiddenPlans, plan)
		delete(hiddenByPlan, plan.ID)
	}
	if len(hiddenByPlan) != 0 {
		return fmt.Errorf("hidden runtime interaction references an unknown public plan")
	}
	behaviorCases := append([]contract.BehaviorCase(nil), request.AcceptancePlan.Cases...)
	behaviorCases = append(behaviorCases, request.HiddenOverlay.Cases...)
	if err := semantic.ValidateContractInteractions(request.Program.Requirements, behaviorCases, request.HiddenOverlay.InteractionCases, hiddenPlans); err != nil {
		return fmt.Errorf("hidden runtime interaction is invalid: %w", err)
	}
	return nil
}

func preflightRuntimeObservers(ctx context.Context, request ExecutionRequest) error {
	caseByPlan := map[string][]semantic.InteractionCase{}
	for _, interaction := range request.TaskView.InteractionCases {
		caseByPlan[interaction.PlanID] = append(caseByPlan[interaction.PlanID], interaction)
	}
	for index, plan := range request.TaskView.ObservationPlans {
		observer := request.Observers[plan.Target]
		preflightRequest := observation.Request{
			WorkspaceRoot: request.Workspace.Root,
			ArtifactsDir:  filepath.Join(request.ArtifactsDir, "observation-preflight", fmt.Sprintf("plan-%02d", index+1)),
			Plan:          plan,
			Cases:         caseByPlan[plan.ID],
			Start:         request.ObservationStarts[plan.StartCommandID],
			ShowLive:      request.ObserveLive,
		}
		result, err := observer.Preflight(ctx, preflightRequest)
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("observer-preflight-%02d.json", index+1)), result); writeErr != nil {
				return fmt.Errorf("persist runtime observer preflight %d: %w", index+1, writeErr)
			}
		}
		if err != nil || !result.Ready {
			return fmt.Errorf("runtime-observer-preflight-failed")
		}
	}
	return nil
}

func runRuntimeObservations(ctx context.Context, request ExecutionRequest, attempt int) ([]observation.Receipt, bool, bool, string, error) {
	caseByPlan := map[string][]semantic.InteractionCase{}
	for _, interaction := range request.TaskView.InteractionCases {
		caseByPlan[interaction.PlanID] = append(caseByPlan[interaction.PlanID], interaction)
	}
	receipts := make([]observation.Receipt, 0, len(request.TaskView.ObservationPlans))
	for index, plan := range request.TaskView.ObservationPlans {
		artifactDir := filepath.Join(request.ArtifactsDir, "observation", fmt.Sprintf("attempt-%02d", attempt), fmt.Sprintf("plan-%02d", index+1))
		receipt := observation.Run(ctx, request.Observers[plan.Target], observation.Request{
			WorkspaceRoot: request.Workspace.Root, ArtifactsDir: artifactDir,
			Plan: plan, Cases: caseByPlan[plan.ID], Start: request.ObservationStarts[plan.StartCommandID], ShowLive: request.ObserveLive,
		})
		receipts = append(receipts, receipt)
		if request.ArtifactsDir != "" {
			if writeErr := writeJSONArtifact(filepath.Join(request.ArtifactsDir, fmt.Sprintf("attempt-%d-observation-%02d.json", attempt, index+1)), receipt); writeErr != nil {
				return receipts, false, false, "", fmt.Errorf("persist observation %d for attempt %d: %w", index+1, attempt, writeErr)
			}
		}
		if receipt.ManualReview {
			return receipts, false, true, "", nil
		}
		if reason := blockingObservationReason(receipt); reason != "" {
			return receipts, false, false, reason, nil
		}
	}
	return receipts, observationsPass(receipts), false, "", nil
}

func blockingObservationReason(receipt observation.Receipt) string {
	if receipt.Status == observation.StatusBlocked {
		return "runtime-observer-" + receipt.StopReason
	}
	if receipt.StopReason == "observation-security-finding" {
		return receipt.StopReason
	}
	if strings.HasPrefix(receipt.StopReason, "observer-preflight-") || strings.HasPrefix(receipt.StopReason, "observer-start-") || strings.HasPrefix(receipt.StopReason, "observer-collect-") || strings.HasPrefix(receipt.StopReason, "observer-stop-") {
		return "runtime-" + receipt.StopReason
	}
	return ""
}

func observationsPass(receipts []observation.Receipt) bool {
	if len(receipts) == 0 {
		return false
	}
	for _, receipt := range receipts {
		if !receipt.Passed || receipt.ManualReview || receipt.Status != observation.StatusPassed {
			return false
		}
	}
	return true
}

func observationFailureFindings(receipts []observation.Receipt) []string {
	findings := []string{}
	for _, receipt := range receipts {
		for _, interaction := range receipt.Cases {
			for _, assertion := range interaction.Assertions {
				if !assertion.Passed {
					findings = append(findings, fmt.Sprintf("interaction %s assertion %s: actual=%q expected=%q", interaction.CaseID, assertion.AssertionID, assertion.Actual, assertion.Expected))
				}
			}
			if interaction.StopReason != "" {
				findings = append(findings, fmt.Sprintf("interaction %s stopped: %s", interaction.CaseID, interaction.StopReason))
			}
		}
	}
	return contract.NormalizeStrings(findings)
}
