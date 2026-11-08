package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestVersionDiscoveryPreservesOrderedCompleteHistory(t *testing.T) {
	for _, prefix := range []string{"run-v", "attempt-0001-v", "delivery-result-v"} {
		t.Run(prefix, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			// Creation order differs from both lexical and numeric order, across 9/10.
			for _, version := range []int{12, 2, 10, 1, 9, 3, 11, 4, 8, 5, 7, 6} {
				if err := root.WriteFile(fmt.Sprintf("%s%020d.json", prefix, version), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"unrelated.json", ".atomic-test.tmp", prefix + "unfinished.tmp"} {
				if err := root.WriteFile(name, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := root.Mkdir(prefix+"directory.json", 0o700); err != nil {
				t.Fatal(err)
			}
			files, err := versionedFiles(root, ".", prefix)
			if err != nil || len(files) != 12 {
				t.Fatalf("history = %v, %v", files, err)
			}
			for index, file := range files {
				if file.version != uint64(index+1) || file.name != fmt.Sprintf("%s%020d.json", prefix, index+1) {
					t.Fatalf("history position %d = %+v", index, file)
				}
			}
			latest, err := latestVersionFile(root, ".", prefix)
			if err != nil || latest != prefix+"00000000000000000012.json" {
				t.Fatalf("latest = %q, %v", latest, err)
			}
			if err := root.Remove(prefix + "00000000000000000009.json"); err != nil {
				t.Fatal(err)
			}
			if _, err := latestVersionFile(root, ".", prefix); err == nil {
				t.Fatal("selected a latest version despite missing historical version 9")
			}
		})
	}
}

func TestVersionDiscoveryRejectsMalformedAndSparseHistory(t *testing.T) {
	for _, suffix := range []string{"1", "00000000000000000000", "00000000000000000003", "18446744073709551615", "18446744073709551616", "0000000000000000000x", "+0000000000000000001", "000000000000000000001", "-0000000000000000001"} {
		t.Run(suffix, func(t *testing.T) {
			directory := t.TempDir()
			root, err := os.OpenRoot(directory)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err := versionedFiles(root, ".", "run-v"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("empty history error = %v", err)
			}
			for _, name := range []string{"run-v00000000000000000001.json", "run-v" + suffix + ".json"} {
				if err := os.WriteFile(filepath.Join(directory, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := latestVersionFile(root, ".", "run-v"); err == nil {
				t.Fatal("selected a latest version from malformed or sparse history")
			}
		})
	}
}

func TestVersionDiscoveryAcrossLargeMixedDirectory(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for i := 300; i > 0; i-- {
		for _, name := range []string{fmt.Sprintf("run-v%020d.json", i), fmt.Sprintf("evidence-%04d.json", i)} {
			if err := root.WriteFile(name, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(want int) {
		t.Helper()
		files, err := versionedFiles(root, ".", "run-v")
		if err != nil || len(files) != want {
			t.Fatalf("history count = %d, want %d: %v", len(files), want, err)
		}
		for i, file := range files {
			if file.version != uint64(i+1) {
				t.Fatalf("history position %d = %+v", i, file)
			}
		}
	}
	check(300)
	if err := root.WriteFile(runFile(301), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check(301)
	if err := root.WriteFile("run-vzzzz.json", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := versionedFiles(root, ".", "run-v"); err == nil {
		t.Fatal("malformed version in a large mixed directory was ignored")
	}
	if err := root.Remove("run-vzzzz.json"); err != nil {
		t.Fatal(err)
	}
	if err := root.Remove(runFile(129)); err != nil {
		t.Fatal(err)
	}
	if _, err := latestVersionFile(root, ".", "run-v"); err == nil {
		t.Fatal("missing history in a large mixed directory was ignored")
	}
}

func BenchmarkVersionDiscoveryMixedDirectory(b *testing.B) {
	for _, versions := range []int{128, 4096} {
		b.Run(fmt.Sprintf("versions=%d", versions), func(b *testing.B) {
			benchmarkVersionDiscovery(b, versions)
		})
	}
}

func benchmarkVersionDiscovery(b *testing.B, versions int) {
	for _, unrelated := range []int{0, 4096} {
		b.Run(fmt.Sprintf("unrelated=%d", unrelated), func(b *testing.B) {
			root, err := os.OpenRoot(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			defer root.Close()
			for i := 1; i <= versions; i++ {
				if err := root.WriteFile(runFile(uint64(i)), nil, 0o600); err != nil {
					b.Fatal(err)
				}
			}
			for i := 0; i < unrelated; i++ {
				if err := root.WriteFile(fmt.Sprintf("evidence-%08d.json", i), nil, 0o600); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				files, err := versionedFiles(root, ".", "run-v")
				if err != nil || len(files) != versions || files[versions-1].version != uint64(versions) {
					b.Fatalf("incorrect history: %v, %v", files, err)
				}
			}
			b.StopTimer()
		})
	}
}
