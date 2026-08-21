package native

import (
	"path/filepath"
	"testing"

	"reasonix/internal/memory"
)

func TestLoadInteractionPreferencesUsesReasonixFeedbackOnly(t *testing.T) {
	root := t.TempDir()
	store := memory.Store{Dir: filepath.Join(root, "project"), GlobalDir: filepath.Join(root, "global")}
	if _, err := store.Save(memory.Memory{Name: "delivery-detail", Type: memory.TypeFeedback, Scope: memory.FactScopeProject, Body: "Explain changed modules and their functions."}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(memory.Memory{Name: "architecture", Type: memory.TypeProject, Scope: memory.FactScopeProject, Body: "Do not inject this project fact as a preference."}); err != nil {
		t.Fatal(err)
	}

	preferences := loadInteractionPreferences(store)
	if len(preferences) != 1 {
		t.Fatalf("preferences = %#v, want one Reasonix feedback memory", preferences)
	}
	if preferences[0].Statement != "Explain changed modules and their functions." || preferences[0].EvidenceID == "" {
		t.Fatalf("preference projection = %#v", preferences[0])
	}
}
