package native

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"reasonix/internal/memory"
)

func TestLoadInteractionPreferencesUsesStructuredAIPFeedbackOnly(t *testing.T) {
	root := t.TempDir()
	store := memory.Store{Dir: filepath.Join(root, "project"), GlobalDir: filepath.Join(root, "global")}
	payload, err := json.Marshal(map[string]string{
		"version": "aip.interaction-preference/v1", "statement": "Explain changed modules and their functions.",
		"delivery": "detailed", "explanation": "unchanged", "question_pacing": "one-at-a-time",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Memory{Name: "aip-interaction-preference", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, ManagedBy: "aip", Locked: true, Body: string(payload)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Memory{Name: "generic-feedback", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, Body: "Keep all answers short."}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Memory{Name: "architecture", Type: memory.TypeProject, Scope: memory.FactScopeProject, Body: "Do not inject this project fact as a preference."}); err != nil {
		t.Fatal(err)
	}

	preferences := loadInteractionPreferences(store)
	if len(preferences) != 1 {
		t.Fatalf("preferences = %#v, want one structured AIP feedback memory", preferences)
	}
	if preferences[0].Statement != "Explain changed modules and their functions." || preferences[0].Delivery != DeliveryDetailed || preferences[0].Explanation != "" || preferences[0].QuestionPacing != QuestionPacingOneAtATime || preferences[0].EvidenceID == "" {
		t.Fatalf("preference projection = %#v", preferences[0])
	}
}

func TestLoadInteractionPreferencesIgnoresLegacyOrInvalidBodies(t *testing.T) {
	root := t.TempDir()
	store := memory.Store{Dir: filepath.Join(root, "project"), GlobalDir: filepath.Join(root, "global")}
	for _, item := range []memory.Memory{
		{Name: "aip-interaction-preference", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, ManagedBy: "aip", Locked: true, Body: "以后按模块详细说明。"},
		{Name: "wrong-version", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, ManagedBy: "aip", Locked: true, Body: `{"version":"future","statement":"x","delivery":"compact"}`},
	} {
		if _, err := store.Save(item); err != nil {
			t.Fatal(err)
		}
	}
	if got := loadInteractionPreferences(store); len(got) != 0 {
		t.Fatalf("legacy or invalid preferences must not be phrase-parsed: %#v", got)
	}
}
