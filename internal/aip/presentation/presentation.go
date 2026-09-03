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
		if delivery.RunID() != run.ID() || delivery.RunLineageID() != run.LineageID() || delivery.Strength() != verification {
			return View{}, fmt.Errorf("Delivery does not match the projected Run and Verification")
		}
		view.Candidate = delivery.CandidatePath()
		view.Limits = delivery.RemainingLimits()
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
		if verification != outcome.Verified {
			return View{}, fmt.Errorf("completed Run requires verified Acceptance")
		}
		view.Summary = "The requested work passed its required checks."
		if delivery != nil && delivery.Status() == outcome.DeliveryCandidate {
			view.RequiredNext = "Review the result before delivery."
		}
	default:
		return View{}, fmt.Errorf("invalid Run status %q", run.Status())
	}
	return view, nil
}

func validVerification(value outcome.VerificationStrength) bool {
	switch value {
	case outcome.Verified, outcome.PartiallyVerified, outcome.Unverified:
		return true
	default:
		return false
	}
}
