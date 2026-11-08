package work_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestRestoreSealedRejectsInvalidContentsBeforeMigration(t *testing.T) {
	for _, scenario := range []string{"modern-candidate", "modern-baseline", "modern-missing-baseline", "modern-missing-manifest", "legacy-changed-without-baseline"} {
		t.Run(scenario, func(t *testing.T) {
			source := t.TempDir()
			if err := os.WriteFile(filepath.Join(source, "data"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			g := work.NewGovernor()
			params := work.NewRunParams{
				ID: "run-restore", ContractRevision: newContract(t, g, "run-restore"),
				SourceWorkspace: source, AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(100, 0),
			}
			if scenario == "legacy-changed-without-baseline" {
				params.SourceWorkspace = ""
			}
			run, err := g.NewRun(params)
			if err != nil {
				t.Fatal(err)
			}
			attempt, err := g.NewAttempt(run, 1, time.Unix(100, 0))
			if err != nil {
				t.Fatal(err)
			}
			factory := work.NewCandidateFactory()
			candidate, err := factory.Create(run, attempt, source)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := g.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0))
			if err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(filepath.Dir(candidate.BaselinePath()), "baseline.json")
			switch scenario {
			case "modern-candidate":
				err = os.WriteFile(filepath.Join(candidate.WorkspacePath(), "data"), []byte("modified"), 0600)
			case "modern-baseline":
				err = os.WriteFile(filepath.Join(candidate.BaselinePath(), "data"), []byte("modified"), 0600)
			case "modern-missing-manifest":
				err = os.Remove(manifest)
			default:
				removeCandidateBaseline(t, run)
				if scenario == "legacy-changed-without-baseline" {
					err = os.WriteFile(filepath.Join(candidate.WorkspacePath(), "data"), []byte("modified"), 0600)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			restored, err := factory.RestoreSealed(run, sealed)
			if err == nil || restored.ID() != "" {
				t.Fatalf("invalid candidate restored: id=%q err=%v", restored.ID(), err)
			}
			if scenario == "modern-missing-baseline" || scenario == "legacy-changed-without-baseline" {
				for _, path := range []string{candidate.BaselinePath(), manifest} {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Fatalf("failed restore recreated baseline: %s, %v", path, err)
					}
				}
			}
			if scenario == "modern-missing-manifest" {
				if _, err := os.Lstat(manifest); !os.IsNotExist(err) {
					t.Fatalf("modern record was silently migrated: %v", err)
				}
			}
			data, err := os.ReadFile(filepath.Join(source, "data"))
			if err != nil || string(data) != "original" {
				t.Fatalf("restore changed source: %q %v", data, err)
			}
		})
	}
}
