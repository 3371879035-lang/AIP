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

// readOnlyRuntimeMechanicalAcceptanceEligible admits one different, equally
// narrow Host-only path: an L2-approved runtime probe over an existing,
// read-only project surface. It never applies to write/create work, runtime
// observation, or a general A2/A3 task. Its command is a regression oracle:
// a successful run proves the requested probe can proceed, not that arbitrary
// complex work is complete.
func readOnlyRuntimeMechanicalAcceptanceEligible(plan graph.MethodPlan, scope contract.ScopeProposal, observationCount, commandCount int) bool {
	return plan.ReadOnlyRuntime &&
		len(scope.ReadPaths) > 0 &&
		len(scope.WritePaths) == 0 &&
		len(scope.CreatePaths) == 0 &&
		observationCount == 0 &&
		commandCount == 1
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

// readOnlyRuntimeMechanicalVerifier freezes the one Host-approved command
// used by a read-only runtime probe. The command must already be green: a
// missing local service is classified before this verifier runs as a human
// prerequisite, while a green probe can be re-run mechanically by Harness.
type readOnlyRuntimeMechanicalVerifier struct{}

func (readOnlyRuntimeMechanicalVerifier) Prepare(_ context.Context, input aipruntime.VerifierInput) (aipruntime.VerifierResult, error) {
	if len(input.Commands) != 1 {
		return aipruntime.VerifierResult{}, errors.New("read-only runtime mechanical verifier requires exactly one command")
	}
	commandID := input.Commands[0].ID
	baselineFound := false
	for _, result := range input.Baseline {
		if result.ID != commandID {
			continue
		}
		baselineFound = true
		if result.TimedOut || result.ExitCode != 0 {
			return aipruntime.VerifierResult{}, fmt.Errorf("read-only runtime mechanical verifier requires green baseline from %q", commandID)
		}
	}
	if !baselineFound {
		return aipruntime.VerifierResult{}, fmt.Errorf("read-only runtime mechanical verifier requires baseline result from %q", commandID)
	}
	requirementIDs := make([]string, 0, len(input.Intent.Requirements))
	for _, requirement := range input.Intent.Requirements {
		requirementIDs = append(requirementIDs, requirement.ID)
	}
	if len(requirementIDs) == 0 {
		return aipruntime.VerifierResult{}, errors.New("read-only runtime mechanical verifier requires frozen requirements")
	}
	return aipruntime.VerifierResult{
		SessionID: "host-read-only-runtime-verifier",
		Plan: contract.AcceptancePlan{
			IntentID:  input.Intent.ID,
			Mode:      contract.VerificationRegressionOnly,
			CommandID: commandID,
			Cases: []contract.BehaviorCase{{
				ID:             "read-only-runtime-probe",
				RequirementIDs: requirementIDs,
				Kind:           contract.BehaviorPositive,
				Given:          "the approved local runtime prerequisite is available",
				When:           "the Host-approved read-only probe runs",
				Then:           "the probe succeeds without changing the project",
				OracleHint:     "host-approved read-only runtime command",
				EvidenceRefs:   []string{"host-read-only-runtime-verification"},
			}},
		},
	}, nil
}
