package native

import (
	"context"
	"errors"
	"fmt"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// directMechanicalAcceptanceEligible admits only the narrow A1 path where the
// Host already has one static, pre-change failure oracle for an exact named
// target. All broader work retains the independent model Verifier.
func directMechanicalAcceptanceEligible(assurance graph.AssuranceLevel, staticDirectScope bool, observationCount, commandCount int) bool {
	return assurance == graph.AssuranceA1 && staticDirectScope && observationCount == 0 && commandCount == 1
}

// directMechanicalVerifier turns one Host-approved static command into an
// existing-failure acceptance plan. It has no model session or code-writing
// ability: PrepareAcceptance still runs the command on the baseline and after
// the Agent Loop, then freezes the resulting evidence fingerprint.
type directMechanicalVerifier struct{}

func (directMechanicalVerifier) Prepare(_ context.Context, input aipruntime.VerifierInput) (aipruntime.VerifierResult, error) {
	if len(input.Commands) != 1 {
		return aipruntime.VerifierResult{}, errors.New("direct mechanical verifier requires exactly one command")
	}
	commandID := input.Commands[0].ID
	baselineFailed := false
	for _, result := range input.Baseline {
		if result.ID == commandID && result.ExitCode != 0 {
			baselineFailed = true
			break
		}
	}
	if !baselineFailed {
		return aipruntime.VerifierResult{}, fmt.Errorf("direct mechanical verifier requires baseline failure from %q", commandID)
	}
	requirementIDs := make([]string, 0, len(input.Intent.Requirements))
	for _, requirement := range input.Intent.Requirements {
		requirementIDs = append(requirementIDs, requirement.ID)
	}
	if len(requirementIDs) == 0 {
		return aipruntime.VerifierResult{}, errors.New("direct mechanical verifier requires frozen requirements")
	}
	return aipruntime.VerifierResult{
		SessionID: "host-mechanical-verifier",
		Plan: contract.AcceptancePlan{
			IntentID:  input.Intent.ID,
			Mode:      contract.VerificationExistingFailure,
			CommandID: commandID,
			Cases: []contract.BehaviorCase{{
				ID:             "direct-static-outcome",
				RequirementIDs: requirementIDs,
				Kind:           contract.BehaviorPositive,
				Given:          "the frozen baseline still lacks the requested direct change",
				When:           "the Host-approved static verification command runs after execution",
				Then:           "the command succeeds and proves the requested direct outcome",
				OracleHint:     "host-approved static verification command",
				EvidenceRefs:   []string{"host-static-verification"},
			}},
		},
	}, nil
}
