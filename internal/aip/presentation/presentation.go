// Package presentation projects AIP-owned records into a concise read-only
// user view. It cannot execute work or mutate authoritative records.
package presentation

import (
	"fmt"

	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

type View struct {
	State                    string                       `json:"state"`
	Summary                  string                       `json:"summary"`
	RequiredNext             string                       `json:"required_next,omitempty"`
	Candidate                string                       `json:"candidate,omitempty"`
	Verification             outcome.VerificationStrength `json:"verification"`
	Limits                   []string                     `json:"limits,omitempty"`
	Conflicts                []string                     `json:"conflicts,omitempty"`
	TechnicalDetailAvailable bool                         `json:"technical_detail_available"`
}

func Project(run work.RunRecord, verification outcome.VerificationStrength, delivery *outcome.DeliveryRecord, evidenceIDs []string) (View, error) {
	if !validVerification(verification) {
		return View{}, fmt.Errorf("invalid verification strength %q", verification)
	}
	view := View{
		State: string(run.Status()), Verification: verification,
		TechnicalDetailAvailable: len(evidenceIDs) > 0,
	}
	if delivery != nil {
		// Delivery records the assessment at application time; the Run may now
		// refer to a newer assessment of the same sealed candidate.
		sameAssessment := run.AcceptanceID() == "" || run.AcceptanceID() == delivery.AcceptanceID()
		if delivery.RunID() != run.ID() || delivery.RunLineageID() != run.LineageID() || (sameAssessment && delivery.Strength() != verification) {
			return View{}, fmt.Errorf("Delivery does not match the projected Run and Verification")
		}
		view.Candidate = delivery.CandidatePath()
		view.Limits = delivery.RemainingLimits()
		for _, item := range delivery.ApplicationItems() {
			if item.State == outcome.ApplicationConflicted {
				view.Conflicts = append(view.Conflicts, item.Path)
			}
		}
	}
	switch run.Status() {
	case work.RunRunning:
		view.Summary = "Work is in progress."
	case work.RunBlocked:
		view.Summary = "Work is paused because the current result needs attention."
		view.RequiredNext = "Address the listed limits, then continue the work."
	case work.RunFailed:
		view.Summary = "Work stopped before a usable result was produced."
		view.RequiredNext = "Review the available details before deciding what to do next."
	case work.RunCancelled:
		view.Summary = "Work was cancelled."
	case work.RunCompleted:
		switch verification {
		case outcome.Verified:
			view.Summary = "The requested work passed its required checks."
		case outcome.PartiallyVerified:
			view.Summary = "The requested work finished with some checks unavailable."
			view.RequiredNext = "Review the verification limits before using or delivering the result."
		case outcome.Unverified:
			view.Summary = "The requested work finished, but its result is not verified."
			view.RequiredNext = "Review the verification limits before using or delivering the result."
		}
		if verification == outcome.Verified && delivery != nil && delivery.Status() == outcome.DeliveryCandidate {
			view.RequiredNext = "Review the result before delivery."
		}
	default:
		return View{}, fmt.Errorf("invalid Run status %q", run.Status())
	}
	return view, nil
}

// ProjectRepairDiagnosis translates a trusted diagnosis into the minimum
// decision a user needs. Detailed failure facts remain in Evidence.
func ProjectRepairDiagnosis(run work.RunRecord, diagnosis outcome.RepairDiagnosis, evidenceIDs []string) (View, error) {
	if run.Status() != work.RunBlocked {
		return View{}, fmt.Errorf("Repair diagnosis can only project a blocked Run")
	}
	if err := diagnosis.Validate(); err != nil {
		return View{}, err
	}
	view := View{
		State: string(run.Status()), Verification: outcome.Unverified,
		TechnicalDetailAvailable: len(evidenceIDs) > 0,
	}
	switch diagnosis.Scope {
	case outcome.RepairNoChange:
		view.Summary = "Work remains paused because another code change is not justified by the evidence."
		view.RequiredNext = "Review or strengthen the available verification evidence."
	case outcome.RepairStructural:
		view.Summary = "Work remains paused because the current approach needs to be reorganized."
		view.RequiredNext = "Replan the approach before another implementation attempt."
	case outcome.RepairNonCode:
		view.Summary = "Work remains paused because the blocker is outside the code."
		view.RequiredNext = "Resolve the environment or human prerequisite before continuing."
	case outcome.RepairSemantic:
		view.Summary = "Work remains paused because the confirmed task meaning needs correction."
		view.RequiredNext = "Correct the intended outcome before continuing."
	case outcome.RepairUnknown:
		view.Summary = "Work remains paused because the current evidence does not justify another change."
		view.RequiredNext = "Gather one more relevant fact or stop this work."
	case outcome.RepairLocal:
		return View{}, fmt.Errorf("local Repair diagnosis permits continuation and is not a paused projection")
	default:
		return View{}, fmt.Errorf("invalid Repair scope %q", diagnosis.Scope)
	}
	return view, nil
}

func ProjectRepairExhausted(run work.RunRecord, evidenceIDs []string) (View, error) {
	if run.Status() != work.RunBlocked {
		return View{}, fmt.Errorf("exhausted Repair can only project a blocked Run")
	}
	return View{
		State:                    string(run.Status()),
		Summary:                  "Work remains paused because the diagnosed repair did not resolve the failure.",
		RequiredNext:             "Revisit the approach or the intended outcome before more implementation work.",
		Verification:             outcome.Unverified,
		TechnicalDetailAvailable: len(evidenceIDs) > 0,
	}, nil
}

func ProjectInterruption(run work.RunRecord) (View, error) {
	if run.Status() != work.RunBlocked {
		return View{}, fmt.Errorf("interruption can only project a blocked Run")
	}
	return View{
		State:        string(run.Status()),
		Summary:      "Work was paused after AIP restarted.",
		RequiredNext: "Continue when you are ready.",
		Verification: outcome.Unverified,
	}, nil
}

func validVerification(value outcome.VerificationStrength) bool {
	switch value {
	case outcome.Verified, outcome.PartiallyVerified, outcome.Unverified:
		return true
	default:
		return false
	}
}
