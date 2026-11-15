package product

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Layout struct {
	Home             string
	StateRoot        string
	CandidateRoot    string
	ConversationRoot string
}

// DefaultHome is the write location for the AIP product. Legacy product homes
// are intentionally not consulted; compatibility readers must opt in to an
// exact legacy file and never redirect new AIP state back there.
func DefaultHome() (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("AIP_HOME")); explicit != "" {
		return cleanAbsolute(explicit)
	}
	if runtime.GOOS == "windows" {
		if root, err := os.UserConfigDir(); err == nil && strings.TrimSpace(root) != "" {
			return cleanAbsolute(filepath.Join(root, "AIP"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return cleanAbsolute(filepath.Join(home, ".aip"))
	}
	return "", fmt.Errorf("AIP home directory is unavailable; set AIP_HOME")
}

func ResolveLayout(home string) (Layout, error) {
	root, err := cleanAbsolute(home)
	if err != nil {
		return Layout{}, err
	}
	state := filepath.Join(root, "state")
	return Layout{
		Home: root, StateRoot: state, CandidateRoot: filepath.Join(root, "candidates"),
		ConversationRoot: filepath.Join(state, "conversations"),
	}, nil
}

func cleanAbsolute(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("AIP home directory is required")
	}
	if path == "~" || strings.HasPrefix(path, "~"+string(filepath.Separator)) || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return "", fmt.Errorf("expand AIP home: user home is unavailable")
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve AIP home: %w", err)
	}
	return filepath.Clean(absolute), nil
}
