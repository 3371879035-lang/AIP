package native

import (
	"strings"

	"reasonix/internal/memory"
)

// interactionPreference is the least-privileged AIP projection of a Reasonix
// feedback memory. It may shape L1's explanation, but it cannot alter the task,
// method, implementation, verification, or independent review.
type interactionPreference struct {
	ID         string
	Statement  string
	EvidenceID string
}

func loadInteractionPreferences(store memory.Store) []interactionPreference {
	memories := store.ListAll()
	result := make([]interactionPreference, 0, len(memories))
	for _, item := range memories {
		if memory.NormalizeType(string(item.Type)) != memory.TypeFeedback {
			continue
		}
		statement := strings.TrimSpace(item.Body)
		if statement == "" {
			statement = strings.TrimSpace(item.Description)
		}
		identity := strings.TrimSpace(item.ID)
		if identity == "" {
			identity = strings.TrimSpace(item.Name)
		}
		if statement == "" || identity == "" {
			continue
		}
		result = append(result, interactionPreference{
			ID:         shortID(string(item.Scope) + ":" + identity),
			Statement:  statement,
			EvidenceID: "reasonix-feedback:" + string(memory.NormalizeFactScope(string(item.Scope))) + ":" + identity,
		})
	}
	return result
}
