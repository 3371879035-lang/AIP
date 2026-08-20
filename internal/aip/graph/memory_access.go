package graph

import (
	"errors"
	"sort"
	"strings"
)

// MemoryAccessPolicy is Host policy for one class of stored information. It
// deliberately separates durable archival from automatic prompt injection.
type MemoryAccessPolicy string

const (
	MemoryAutomatic           MemoryAccessPolicy = "automatic"
	MemoryExplicitRequestOnly MemoryAccessPolicy = "explicit-request-only"
	MemoryNever               MemoryAccessPolicy = "never"
)

type HistoricalExperienceMode string

const (
	HistoricalSuggest HistoricalExperienceMode = "suggest"
	HistoricalReuse   HistoricalExperienceMode = "reuse"
)

// HistoricalExperienceRequest is a Host-validated record of a top-level user
// request to inspect prior AIP experience. UserQuote must be a verbatim span
// of the current request; a model cannot invent or broaden this authority.
type HistoricalExperienceRequest struct {
	ID           string                   `json:"id"`
	TaskHash     string                   `json:"task_hash"`
	RevisionHash string                   `json:"revision_hash"`
	UserQuote    string                   `json:"user_quote"`
	Query        string                   `json:"query"`
	Mode         HistoricalExperienceMode `json:"mode"`
}

func (r HistoricalExperienceRequest) Validate() error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.TaskHash) == "" || strings.TrimSpace(r.RevisionHash) == "" {
		return errors.New("historical experience request requires id, task and revision hashes")
	}
	if strings.TrimSpace(r.UserQuote) == "" || strings.TrimSpace(r.Query) == "" {
		return errors.New("historical experience request requires a user quote and query")
	}
	if r.Mode != HistoricalSuggest && r.Mode != HistoricalReuse {
		return errors.New("historical experience request has invalid mode")
	}
	return nil
}

// HistoricalExperienceSuggestion is the safe, structured result of an
// explicit history lookup. It contains evidence-backed facts separately from
// revisable attributions and never carries a private transcript.
type HistoricalExperienceSuggestion struct {
	RequestID            string                   `json:"request_id"`
	EpisodeID            string                   `json:"episode_id"`
	SuggestedUse         string                   `json:"suggested_use"`
	CurrentDifferences   []string                 `json:"current_differences,omitempty"`
	Facts                []string                 `json:"facts,omitempty"`
	Attributions         []string                 `json:"attributions,omitempty"`
	Actions              []string                 `json:"actions,omitempty"`
	EvidenceIDs          []string                 `json:"evidence_ids"`
	Limitations          []string                 `json:"limitations,omitempty"`
	Mode                 HistoricalExperienceMode `json:"mode"`
	ReuseConfirmedByUser bool                     `json:"reuse_confirmed_by_user"`
}

func (s HistoricalExperienceSuggestion) Normalize() HistoricalExperienceSuggestion {
	s.RequestID = strings.TrimSpace(s.RequestID)
	s.EpisodeID = strings.TrimSpace(s.EpisodeID)
	s.SuggestedUse = strings.TrimSpace(s.SuggestedUse)
	s.CurrentDifferences = normalizedStrings(s.CurrentDifferences)
	s.Facts = normalizedStrings(s.Facts)
	s.Attributions = normalizedStrings(s.Attributions)
	s.Actions = normalizedStrings(s.Actions)
	s.EvidenceIDs = normalizedStrings(s.EvidenceIDs)
	s.Limitations = normalizedStrings(s.Limitations)
	return s
}

func (s HistoricalExperienceSuggestion) Validate() error {
	s = s.Normalize()
	if s.RequestID == "" || s.EpisodeID == "" || s.SuggestedUse == "" || len(s.EvidenceIDs) == 0 {
		return errors.New("historical experience suggestion is incomplete")
	}
	if s.Mode != HistoricalSuggest && s.Mode != HistoricalReuse {
		return errors.New("historical experience suggestion has invalid mode")
	}
	if s.ReuseConfirmedByUser && s.Mode != HistoricalReuse {
		return errors.New("only an explicit reuse request may confirm reuse")
	}
	return nil
}

func normalizedStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			seen[value] = true
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
