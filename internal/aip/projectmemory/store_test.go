package projectmemory

import (
	"path/filepath"
	"testing"
)

func TestProjectStoresShareOpaqueProjectKey(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(t.TempDir(), "private-project")
	experienceStore, experienceKey, err := ExperienceStore(home, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	feedbackStore, feedbackKey, err := FeedbackStore(home, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if experienceKey != feedbackKey || filepath.Base(experienceStore.Dir) != experienceKey[:16] || filepath.Base(feedbackStore.Dir) != feedbackKey[:16] {
		t.Fatalf("project memory scope drifted: experience=%q feedback=%q", experienceStore.Dir, feedbackStore.Dir)
	}
}
