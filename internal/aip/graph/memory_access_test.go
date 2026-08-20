package graph

import "testing"

func TestHistoricalExperienceRequestRejectsMissingUserAuthority(t *testing.T) {
	request := HistoricalExperienceRequest{ID: "request", TaskHash: "task", RevisionHash: "revision", Query: "fix parser", Mode: HistoricalSuggest}
	if err := request.Validate(); err == nil {
		t.Fatal("request without a user quote was accepted")
	}
	request.UserQuote = "参考以前"
	if err := request.Validate(); err != nil {
		t.Fatalf("valid explicit request rejected: %v", err)
	}
}

func TestHistoricalExperienceSuggestionRequiresReuseAuthorization(t *testing.T) {
	suggestion := HistoricalExperienceSuggestion{RequestID: "request", EpisodeID: "episode", SuggestedUse: "adapt", EvidenceIDs: []string{"review"}, Mode: HistoricalSuggest, ReuseConfirmedByUser: true}
	if err := suggestion.Validate(); err == nil {
		t.Fatal("suggest-only history was allowed to authorize reuse")
	}
	suggestion.Mode = HistoricalReuse
	if err := suggestion.Validate(); err != nil {
		t.Fatalf("explicit reuse suggestion rejected: %v", err)
	}
}
