package projectmemory

import (
	"path/filepath"
	"testing"
)

func TestProjectExperienceStoreUsesOpaqueProjectKey(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(t.TempDir(), "private-project")
	experienceStore, experienceKey, err := ExperienceStore(home, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(experienceStore.Dir) != experienceKey[:16] {
		t.Fatalf("project memory scope drifted: experience=%q", experienceStore.Dir)
	}
}
