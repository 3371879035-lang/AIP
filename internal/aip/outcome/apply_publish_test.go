package outcome

import (
	"os"
	"testing"

	"reasonix/internal/aip/work"
)

func TestPublishApplicationCreateNeverReplacesConcurrentFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("staging.txt", []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := publishApplicationCreate(root, "staging.txt", "target.txt"); err == nil {
		t.Fatal("create replaced a concurrently published source file")
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "user" {
		t.Fatalf("concurrent source bytes = %q, %v", data, err)
	}
	if _, err := root.Stat("staging.txt"); !os.IsNotExist(err) {
		t.Fatalf("failed create left staging file: %v", err)
	}
}

func TestPublishApplicationUpdateFailurePreservesSource(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("target", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target/user.txt", []byte("user"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("staging.txt", []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflict, err := publishGuardedExisting(root, "staging.txt", "target", "guard", ApplicationItem{
		Path: "target", Kind: work.ChangeUpdate, BaselineHash: digest([]byte("baseline")), BaselineMode: 0o600,
		CandidateHash: digest([]byte("candidate")), Mode: 0o600,
	})
	if err != nil || !conflict {
		t.Fatalf("non-file target should be preserved as a conflict: conflict=%v err=%v", conflict, err)
	}
	data, err := root.ReadFile("target/user.txt")
	if err != nil || string(data) != "user" {
		t.Fatalf("source changed after failed replacement: %q, %v", data, err)
	}
	if _, err := root.Stat("staging.txt"); !os.IsNotExist(err) {
		t.Fatalf("failed update left staging file: %v", err)
	}
}

func TestGuardedUpdateCleansStagingAcrossRecoveryAndConflict(t *testing.T) {
	for _, test := range []struct {
		name, guard, target, wantTarget, wantGuard string
		conflict                                   bool
	}{
		{name: "fresh", target: "baseline", wantTarget: "candidate"},
		{name: "resume-guard", guard: "baseline", wantTarget: "candidate"},
		{name: "already-applied", guard: "baseline", target: "candidate", wantTarget: "candidate"},
		{name: "restored-baseline", guard: "baseline", target: "baseline", wantTarget: "candidate"},
		{name: "concurrent-edit", guard: "baseline", target: "user edit", wantTarget: "user edit", conflict: true},
		{name: "restore-changed-guard", guard: "changed guard", wantTarget: "changed guard", conflict: true},
		{name: "preserve-both", guard: "changed guard", target: "user edit", wantTarget: "user edit", wantGuard: "changed guard", conflict: true},
		{name: "missing-source", conflict: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			for path, value := range map[string]string{"guard": test.guard, "target": test.target, "staging": "candidate", "unrelated": "keep"} {
				if value != "" {
					if err := root.WriteFile(path, []byte(value), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			info, err := root.Stat("staging")
			if err != nil {
				t.Fatal(err)
			}
			mode := uint32(info.Mode().Perm())
			conflict, err := publishGuardedExisting(root, "staging", "target", "guard", ApplicationItem{
				Path: "target", Kind: work.ChangeUpdate, BaselineHash: digest([]byte("baseline")), BaselineMode: mode,
				CandidateHash: digest([]byte("candidate")), Mode: mode,
			})
			if err != nil || conflict != test.conflict {
				t.Fatalf("publication: conflict=%v want=%v err=%v", conflict, test.conflict, err)
			}
			for path, want := range map[string]string{"target": test.wantTarget, "guard": test.wantGuard, "staging": "", "unrelated": "keep"} {
				got, err := root.ReadFile(path)
				if want == "" {
					if !os.IsNotExist(err) {
						t.Fatalf("unexpected path %s: %q %v", path, got, err)
					}
				} else if err != nil || string(got) != want {
					t.Fatalf("%s: got %q want %q err=%v", path, got, want, err)
				}
			}
		})
	}
}

func TestGuardedUpdateRestoresSourceWhenCandidatePublicationFails(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("baseline"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Stat("target.txt")
	if err != nil {
		t.Fatal(err)
	}
	mode := uint32(info.Mode().Perm())
	item := ApplicationItem{
		Path: "target.txt", Kind: work.ChangeUpdate,
		BaselineHash: digest([]byte("baseline")), BaselineMode: mode,
		CandidateHash: digest([]byte("candidate")), Mode: mode,
	}
	conflicted, err := publishGuardedExisting(root, "missing-staging.txt", "target.txt", "guard.txt", item)
	if err != nil || !conflicted {
		t.Fatalf("publication result conflicted=%v err=%v", conflicted, err)
	}
	data, err := root.ReadFile("target.txt")
	if err != nil || string(data) != "baseline" {
		t.Fatalf("source after failed publication=%q, %v", data, err)
	}
	if _, err := root.Lstat("guard.txt"); !os.IsNotExist(err) {
		t.Fatalf("restored source retained guard: %v", err)
	}
}
