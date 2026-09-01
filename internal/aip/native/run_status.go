package native

import (
	"strings"

	"reasonix/internal/aip/contract"
)

// runStatusAxes is the AIP-owned projection of one legacy workflow state.
// The legacy State remains on the public contract while older sessions and UI
// consumers migrate, but it no longer has to carry run, delivery, and
// verification meaning at the same time.
type runStatusAxes struct {
	Run          contract.RunState
	Delivery     contract.DeliveryState
	Verification contract.VerificationState
}

func legacyRunStatusAxes(state contract.State, stopReason string, needsInput bool) runStatusAxes {
	axes := runStatusAxes{
		Run:          contract.RunStateRunning,
		Delivery:     contract.DeliveryStateNone,
		Verification: contract.VerificationStateUnverified,
	}
	if strings.EqualFold(strings.TrimSpace(stopReason), "user-cancelled") {
		axes.Run = contract.RunStateCancelled
		return axes
	}
	switch state {
	case contract.StateGuiding, contract.StateNeedsInput, contract.StateRepair, contract.StateNeedsHumanReview:
		axes.Run = contract.RunStateBlocked
	case contract.StateReady:
		axes.Run = contract.RunStateCompleted
		axes.Delivery = contract.DeliveryStateCandidate
		axes.Verification = contract.VerificationStateVerified
	case contract.StateAccepted:
		axes.Run = contract.RunStateCompleted
		axes.Delivery = contract.DeliveryStateDelivered
		axes.Verification = contract.VerificationStateVerified
	case contract.StateRejected:
		axes.Run = contract.RunStateCancelled
	case contract.StateRolledBack:
		axes.Run = contract.RunStateCancelled
		axes.Verification = contract.VerificationStateVerified
	default:
		if needsInput {
			axes.Run = contract.RunStateBlocked
		}
	}
	return axes
}

func normalizeRunStatusAxes(status contract.AIPRunStatus) contract.AIPRunStatus {
	projected := legacyRunStatusAxes(status.State, status.StopReason, status.NeedsInput)
	if status.RunState == "" {
		status.RunState = projected.Run
	}
	if status.DeliveryState == "" {
		status.DeliveryState = projected.Delivery
	}
	if status.VerificationState == "" {
		status.VerificationState = projected.Verification
	}
	return status
}
