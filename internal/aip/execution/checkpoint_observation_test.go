package execution

import "testing"

func TestPartialObservationDoesNotInventChanges(t *testing.T) {
	old, next := "old", "next"
	snapshot := func(content *string, present, complete bool) fileObservation {
		files := make(map[string]*string)
		if present {
			files["result.txt"] = content
		}
		return fileObservation{files: files, complete: complete}
	}
	for _, tc := range []struct {
		name          string
		before, after fileObservation
		changes       int
	}{
		{"unread-is-not-deleted", snapshot(&old, true, true), snapshot(nil, true, true), 0},
		{"unread-is-not-created", snapshot(nil, true, true), snapshot(&next, true, true), 0},
		{"interrupted-scan-is-not-deletion", snapshot(&old, true, true), snapshot(nil, false, false), 0},
		{"interrupted-scan-is-not-creation", snapshot(nil, false, false), snapshot(&next, true, true), 0},
		{"known-change-in-partial-scan", snapshot(&old, true, false), snapshot(&next, true, false), 1},
		{"proven-creation", snapshot(nil, false, true), snapshot(&next, true, true), 1},
		{"proven-deletion", snapshot(&old, true, true), snapshot(nil, false, true), 1},
		{"unchanged", snapshot(&old, true, true), snapshot(&old, true, true), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := observedChanges(t.TempDir(), tc.before, tc.after); len(got) != tc.changes {
				t.Fatalf("changes = %+v, want %d", got, tc.changes)
			}
		})
	}
}
