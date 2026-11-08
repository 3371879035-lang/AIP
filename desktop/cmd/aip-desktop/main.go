package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

var version = "dev"

func main() {
	if err := runDesktop(); err != nil {
		fmt.Fprintln(os.Stderr, "AIP:", err)
		os.Exit(1)
	}
}

func runDesktop() error {
	if len(os.Args) == 2 && os.Args[1] == "--host" {
		app, err := NewApp()
		if err != nil {
			return err
		}
		return serveDesktop(context.Background(), app, os.Stdin, os.Stdout)
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	root := filepath.Dir(executable)
	if _, err := os.Stat(filepath.Join(root, "desktop", "AIPDesktop.exe")); os.IsNotExist(err) {
		data, err := os.ReadFile(filepath.Join(root, "current.json"))
		if err != nil {
			return fmt.Errorf("desktop runtime is not packaged: %w", err)
		}
		var installed struct {
			ActiveDir string `json:"activeDir"`
		}
		if err := json.Unmarshal(data, &installed); err != nil {
			return err
		}
		if !filepath.IsLocal(installed.ActiveDir) || installed.ActiveDir == "." {
			return fmt.Errorf("invalid installed desktop path")
		}
		root = filepath.Join(root, installed.ActiveDir)
	}
	cmd := exec.Command(filepath.Join(root, "desktop", "AIPDesktop.exe"))
	cmd.Env = append(os.Environ(), "AIP_DESKTOP_HOST="+filepath.Join(root, "AIP.exe"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
