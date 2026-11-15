package work

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Setup, integrity checks and logical storage accounting are outside timings.
// The optional source tree is copied once; no benchmark writes to that tree.
func BenchmarkCandidateLifecycle(b *testing.B) {
	source := b.TempDir()
	if path := os.Getenv("AIP_BENCH_SOURCE"); path != "" {
		if err := os.CopyFS(source, os.DirFS(path)); err != nil {
			b.Fatal(err)
		}
	} else if err := os.WriteFile(filepath.Join(source, "data"), make([]byte, 8<<20), 0o600); err != nil {
		b.Fatal(err)
	}
	benchmarkCandidateLifecycle(b, source)
}

// Same bytes as the single-file fixture, spread across a small project tree.
func BenchmarkCandidateProjectLifecycle(b *testing.B) {
	source := b.TempDir()
	data := make([]byte, 32<<10)
	for i := 0; i < 256; i++ {
		dir := filepath.Join(source, fmt.Sprintf("module-%02d", i/16))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			b.Fatal(err)
		}
		data[0] = byte(i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%03d", i)), data, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	benchmarkCandidateLifecycle(b, source)
	b.Run("parallel_create_2", func(b *testing.B) {
		b.StopTimer()
		b.ReportAllocs()
		var retained int64
		for i := 0; i < b.N; i++ {
			var runs [2]RunRecord
			var attempts [2]AttemptRecord
			var candidates [2]Candidate
			for j := range runs {
				_, runs[j], attempts[j] = benchmarkRunningWork(b, source)
			}
			finished := make(chan error, 2)
			b.StartTimer()
			for j := range runs {
				go func(j int) {
					var err error
					candidates[j], err = NewCandidateFactory().Create(runs[j], attempts[j], source)
					finished <- err
				}(j)
			}
			errors := [2]error{<-finished, <-finished}
			b.StopTimer()
			for _, err := range errors {
				if err != nil {
					b.Fatal(err)
				}
			}
			if candidates[0].WorkspacePath() == candidates[1].WorkspacePath() {
				b.Fatal("parallel candidates shared a writable directory")
			}
			for j, candidate := range candidates {
				if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "parallel-result"), []byte{byte(j)}, 0o600); err != nil {
					b.Fatal(err)
				}
				bytes, _ := benchmarkTreeSize(b, runs[j].CandidateWorkspaceRoot())
				retained += bytes
			}
			for j, candidate := range candidates {
				data, err := os.ReadFile(filepath.Join(candidate.WorkspacePath(), "parallel-result"))
				if err != nil || len(data) != 1 || data[0] != byte(j) {
					b.Fatal("parallel writes crossed candidate boundaries")
				}
				for _, path := range []string{source, candidate.BaselinePath()} {
					if _, err := os.Stat(filepath.Join(path, "parallel-result")); !os.IsNotExist(err) {
						b.Fatal("candidate write reached source or baseline")
					}
				}
			}
		}
		b.ReportMetric(float64(retained)/float64(b.N), "retained-B/batch")
	})
}

func benchmarkCandidateLifecycle(b *testing.B, source string) {
	sourceHash, err := stableTreeHashFS(os.DirFS(source))
	if err != nil {
		b.Fatal(err)
	}
	sourceBytes, sourceFiles := benchmarkTreeSize(b, source)
	for _, phase := range []string{"create", "continue_failed", "continue_sealed", "recover_existing"} {
		b.Run(phase, func(b *testing.B) {
			b.StopTimer()
			b.ReportAllocs()
			var retainedBytes, retainedFiles int64
			for i := 0; i < b.N; i++ {
				g, run, attempt := benchmarkRunningWork(b, source)
				factory := NewCandidateFactory()
				var next AttemptRecord
				if phase != "create" {
					candidate, err := factory.Create(run, attempt, source)
					if err != nil {
						b.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(candidate.WorkspacePath(), "aip-benchmark-result"), []byte("result"), 0o600); err != nil {
						b.Fatal(err)
					}
					if phase == "continue_sealed" {
						attempt, err = g.SucceedAttempt(run, attempt, candidate, time.Unix(2, 0))
					} else {
						attempt, err = g.FailAttempt(run, attempt, "retry", time.Unix(2, 0))
					}
					if err != nil {
						b.Fatal(err)
					}
					run, err = g.BlockRun(run, "retry", time.Unix(2, 0))
					if err != nil {
						b.Fatal(err)
					}
					run, next, err = g.ResumeRun(run, time.Unix(3, 0))
					if err != nil {
						b.Fatal(err)
					}
					if phase == "recover_existing" {
						if _, err := factory.Continue(run, attempt, next); err != nil {
							b.Fatal(err)
						}
					}
				}
				beforeBytes, beforeFiles := benchmarkTreeSize(b, run.CandidateWorkspaceRoot())
				var candidate Candidate
				b.StartTimer()
				if phase == "create" {
					candidate, err = factory.Create(run, attempt, source)
				} else {
					candidate, err = factory.Continue(run, attempt, next)
				}
				b.StopTimer()
				if err != nil || candidate.SourceHash() != sourceHash {
					b.Fatalf("candidate lost baseline: %v", err)
				}
				if phase != "create" {
					data, err := os.ReadFile(filepath.Join(candidate.WorkspacePath(), "aip-benchmark-result"))
					if err != nil || string(data) != "result" {
						b.Fatalf("continuation lost work: %q, %v", data, err)
					}
				}
				afterBytes, afterFiles := benchmarkTreeSize(b, run.CandidateWorkspaceRoot())
				retainedBytes += afterBytes - beforeBytes
				retainedFiles += afterFiles - beforeFiles
				if phase == "recover_existing" && (afterBytes != beforeBytes || afterFiles != beforeFiles) {
					b.Fatal("recovery created an additional copy")
				}
			}
			b.ReportMetric(float64(sourceBytes), "source-B")
			b.ReportMetric(float64(sourceFiles), "source-files")
			b.ReportMetric(float64(retainedBytes)/float64(b.N), "retained-B/op")
			b.ReportMetric(float64(retainedFiles)/float64(b.N), "retained-files/op")
		})
	}
	if after, err := stableTreeHashFS(os.DirFS(source)); err != nil || after != sourceHash {
		b.Fatalf("benchmark changed source fixture: %v", err)
	}
}

func benchmarkTreeSize(b *testing.B, root string) (bytes, files int64) {
	b.Helper()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err == nil {
			bytes += info.Size()
			files++
		}
		return err
	})
	if err != nil {
		b.Fatal(err)
	}
	return bytes, files
}
