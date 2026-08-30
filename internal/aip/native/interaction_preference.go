package native

import (
	"encoding/json"
	"strings"

	"reasonix/internal/memory"
)

// interactionPreference is the least-privileged AIP projection of a Reasonix
// feedback memory. It may shape L1's explanation, but it cannot alter the task,
// method, implementation, verification, or independent review.
type interactionPreference struct {
	ID             string
	Statement      string
	Delivery       DeliveryStyle
	Explanation    ExplanationStyle
	QuestionPacing QuestionPacing
	EvidenceID     string
}

const interactionPreferenceVersion = "aip.interaction-preference/v1"

func loadInteractionPreferences(store memory.Store) []interactionPreference {
	memories := store.ListAll()
	result := make([]interactionPreference, 0, len(memories))
	for _, item := range memories {
		if memory.NormalizeType(string(item.Type)) != memory.TypeFeedback || strings.TrimSpace(item.ManagedBy) != "aip" || !item.Locked || strings.TrimSpace(item.Name) != "aip-interaction-preference" {
			continue
		}
		var payload struct {
			Version        string `json:"version"`
			Statement      string `json:"statement"`
			Delivery       string `json:"delivery"`
			Explanation    string `json:"explanation"`
			QuestionPacing string `json:"question_pacing"`
		}
		if err := json.Unmarshal([]byte(item.Body), &payload); err != nil || payload.Version != interactionPreferenceVersion {
			continue
		}
		statement := strings.TrimSpace(payload.Statement)
		identity := strings.TrimSpace(item.ID)
		if identity == "" {
			identity = strings.TrimSpace(item.Name)
		}
		if statement == "" || identity == "" {
			continue
		}
		preference, ok := structuredInteractionPreference(payload.Delivery, payload.Explanation, payload.QuestionPacing)
		if !ok {
			continue
		}
		preference.ID = shortID(string(item.Scope) + ":" + identity)
		preference.Statement = statement
		preference.EvidenceID = "aip-feedback:" + string(memory.NormalizeFactScope(string(item.Scope))) + ":" + identity
		result = append(result, preference)
	}
	return result
}

func structuredInteractionPreference(delivery, explanation, pacing string) (interactionPreference, bool) {
	var preference interactionPreference
	switch DeliveryStyle(strings.TrimSpace(delivery)) {
	case "", "unchanged":
	case DeliveryCompact, DeliveryNormal, DeliveryDetailed:
		preference.Delivery = DeliveryStyle(strings.TrimSpace(delivery))
	default:
		return interactionPreference{}, false
	}
	switch ExplanationStyle(strings.TrimSpace(explanation)) {
	case "", "unchanged":
	case ExplanationExpert, ExplanationStandard, ExplanationFoundational:
		preference.Explanation = ExplanationStyle(strings.TrimSpace(explanation))
	default:
		return interactionPreference{}, false
	}
	switch QuestionPacing(strings.TrimSpace(pacing)) {
	case "", "unchanged":
	case QuestionPacingDefault, QuestionPacingOneAtATime:
		preference.QuestionPacing = QuestionPacing(strings.TrimSpace(pacing))
	default:
		return interactionPreference{}, false
	}
	return preference, true
}
