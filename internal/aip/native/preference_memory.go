package native

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/feedback"
	"reasonix/internal/aip/graph"
)

// recordPreferenceContextUse records that a host-approved preference was
// projected into a responsibility-specific context. It is evidence of use,
// not proof that the preference caused a successful result.
func recordPreferenceContextUse(store feedback.Store, sessionID string, views responsibilityArbitration) error {
	for _, entry := range []struct {
		role string
		view graph.ContextArbitrationView
	}{
		{"l1", views.L1}, {"l2", views.L2}, {"l3", views.L3},
	} {
		items := append(append([]graph.ContextItem(nil), entry.view.Focal...), entry.view.Ambient...)
		for _, item := range items {
			if item.Bank != graph.ContextPreference {
				continue
			}
			candidateID := strings.TrimPrefix(item.ID, "context-preference-")
			if candidateID == "" || candidateID == item.ID {
				continue
			}
			_, err := store.RecordPreferenceUse(feedback.PreferenceUseReceipt{
				ID: fmt.Sprintf("use-%s-%s-%s", sessionID, entry.role, candidateID), CandidateID: candidateID,
				TaskHash: entry.view.TaskHash, RevisionHash: entry.view.RevisionHash,
				Decision: "presented to " + entry.role, ContextHash: entry.view.Hash,
				Outcome: feedback.UseUnknown, EvidenceIDs: append([]string(nil), item.EvidenceIDs...),
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}
