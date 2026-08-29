package aipcli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func discoverToolchainsDir() string {
	if value := strings.TrimSpace(os.Getenv("AIP_TOOLCHAINS_HOME")); value != "" {
		return value
	}
	starts := []string{}
	if cwd, err := os.Getwd(); err == nil {
		starts = append(starts, cwd)
	}
	if executable, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(executable))
	}
	if _, source, _, ok := runtime.Caller(0); ok {
		starts = append(starts, filepath.Dir(source))
	}
	fallback := ""
	for _, start := range starts {
		current := filepath.Clean(start)
		for depth := 0; depth < 6; depth++ {
			candidate := filepath.Join(current, ".toolchains")
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				if hasManagedPythonToolchain(candidate) {
					return candidate
				}
				if fallback == "" {
					fallback = candidate
				}
			}
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	return fallback
}

func hasManagedPythonToolchain(root string) bool {
	name := "python"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	matches, err := filepath.Glob(filepath.Join(root, "python-*-standalone", "python", name))
	if err != nil {
		return false
	}
	for _, match := range matches {
		if info, statErr := os.Stat(match); statErr == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func findSessionDir(root, runID string) string {
	if strings.TrimSpace(runID) == "" {
		return ""
	}
	var found string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || found != "" {
			return err
		}
		if entry.IsDir() && entry.Name() == runID {
			found = path
			return filepath.SkipDir
		}
		return nil
	})
	return found
}
