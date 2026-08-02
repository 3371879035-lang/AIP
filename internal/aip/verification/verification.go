// Package verification owns acceptance-test proposals and their isolation
// rules. It deliberately does not execute worker code.
package verification

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/intent"
	"reasonix/internal/aip/semantic"
)

type TestProposal struct {
	BehaviorCases []contract.BehaviorCase `json:"behavior_cases"`
	UnifiedDiff   []byte                  `json:"-"`
	PublicPaths   []string                `json:"public_paths"`
	SessionID     string                  `json:"session_id"`
}

type FrozenTests struct {
	PlanHash       string `json:"plan_hash"`
	PublicPatchSHA string `json:"public_patch_sha256"`
	OverlaySHA     string `json:"hidden_overlay_sha256"`
	Frozen         bool   `json:"frozen"`
}

type HiddenOverlay struct {
	CaseIDs     []string `json:"case_ids"`
	TestContent string   `json:"-"`
}

type VerifierInput struct {
	SessionID         string
	Source            semantic.SourceRecord
	Requirements      semantic.RequirementRevision
	ExistingTestPaths []string
	AllowedTestPaths  []string
}

type BaselineResult struct {
	CommandID string
	ExitCode  int
	Output    string
}

type FrozenAcceptance struct {
	Plan       contract.AcceptancePlan `json:"plan"`
	PublicHash string                  `json:"public_hash"`
	HiddenHash string                  `json:"hidden_hash"`
	PlanHash   string                  `json:"plan_hash"`
	Frozen     bool                    `json:"frozen"`
}

// ValidateProposal ensures a verifier cannot alter production scope or
// smuggle hidden test content into the worker-facing proposal.
func ValidateProposal(proposal TestProposal, allowedTestPaths []string, hidden HiddenOverlay) error {
	if strings.TrimSpace(proposal.SessionID) == "" {
		return fmt.Errorf("verifier proposal requires an independent session")
	}
	if len(proposal.BehaviorCases) == 0 {
		return fmt.Errorf("verifier proposal requires behavior cases")
	}
	allowed := make(map[string]struct{}, len(allowedTestPaths))
	for _, path := range allowedTestPaths {
		allowed[normalizePath(path)] = struct{}{}
	}
	for _, path := range proposal.PublicPaths {
		if _, ok := allowed[normalizePath(path)]; !ok {
			return fmt.Errorf("verifier test path %q is outside the approved test directory", path)
		}
	}
	if strings.TrimSpace(hidden.TestContent) != "" && strings.Contains(string(proposal.UnifiedDiff), hidden.TestContent) {
		return fmt.Errorf("hidden overlay content leaked into verifier proposal")
	}
	return nil
}

func FreezeVerifierOutput(input VerifierInput, proposal TestProposal, mode contract.VerificationMode, commandID string, baseline []BaselineResult, hidden HiddenOverlay) (FrozenAcceptance, error) {
	if strings.TrimSpace(input.SessionID) == "" || input.SessionID != proposal.SessionID {
		return FrozenAcceptance{}, fmt.Errorf("verifier session boundary is invalid")
	}
	if err := ValidateProposal(proposal, input.AllowedTestPaths, hidden); err != nil {
		return FrozenAcceptance{}, err
	}
	cases := make([]contract.BehaviorCase, len(proposal.BehaviorCases))
	copy(cases, proposal.BehaviorCases)
	plan := contract.AcceptancePlan{IntentID: input.Source.ID, Mode: mode, CommandID: commandID, Cases: cases}
	if mode == contract.VerificationGeneratedFailure && !anyBaselineFailed(baseline, commandID) {
		return FrozenAcceptance{}, fmt.Errorf("generated acceptance test did not fail on baseline")
	}
	if mode == contract.VerificationExistingFailure && !anyBaselineFailed(baseline, commandID) {
		return FrozenAcceptance{}, fmt.Errorf("existing failure is not reproducible on baseline")
	}
	plan.PublicTestPatchSHA256 = hashBytes(proposal.UnifiedDiff)
	plan.HiddenOverlaySHA256 = hashBytes([]byte(hidden.TestContent))
	plan.Frozen = true
	plan, planHash, err := intent.FreezeAcceptancePlan(requirementList(input.Requirements), plan)
	if err != nil {
		return FrozenAcceptance{}, err
	}
	return FrozenAcceptance{Plan: plan, PublicHash: plan.PublicTestPatchSHA256, HiddenHash: plan.HiddenOverlaySHA256, PlanHash: planHash, Frozen: true}, nil
}

func requirementList(revision semantic.RequirementRevision) []contract.Requirement {
	out := make([]contract.Requirement, 0, len(revision.Requirements))
	for _, req := range revision.Requirements {
		out = append(out, contract.Requirement{ID: req.ID, Description: req.Description})
	}
	return out
}

func anyBaselineFailed(results []BaselineResult, commandID string) bool {
	for _, result := range results {
		if result.CommandID == commandID && result.ExitCode != 0 {
			return true
		}
	}
	return false
}

func hashBytes(value []byte) string { sum := sha256.Sum256(value); return fmt.Sprintf("%x", sum[:]) }

func FreezeTests(plan contract.AcceptancePlan, proposal TestProposal, allowedTestPaths []string, publicHash, overlayHash string) (FrozenTests, error) {
	if err := ValidateProposal(proposal, allowedTestPaths, HiddenOverlay{}); err != nil {
		return FrozenTests{}, err
	}
	if strings.TrimSpace(publicHash) == "" {
		return FrozenTests{}, fmt.Errorf("public test patch hash is required")
	}
	planHash, err := contract.SHA256(contract.NormalizeAcceptancePlan(plan))
	if err != nil {
		return FrozenTests{}, err
	}
	return FrozenTests{PlanHash: planHash, PublicPatchSHA: publicHash, OverlaySHA: strings.TrimSpace(overlayHash), Frozen: true}, nil
}

func normalizePath(path string) string { return strings.ReplaceAll(strings.TrimSpace(path), "\\", "/") }
