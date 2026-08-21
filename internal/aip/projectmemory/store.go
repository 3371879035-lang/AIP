package projectmemory

import (
	"errors"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/experience"
)

func ExperienceStore(home, projectRoot string) (experience.Store, string, error) {
	home, projectRoot, projectKey, err := scope(home, projectRoot)
	if err != nil {
		return experience.Store{}, "", err
	}
	return experience.NewStore(filepath.Join(home, "aip-experience", projectKey[:16])), projectKey, nil
}

func scope(home, projectRoot string) (string, string, string, error) {
	home = strings.TrimSpace(home)
	if home == "" {
		return "", "", "", errors.New("project memory home is required")
	}
	absRoot, err := filepath.Abs(filepath.Clean(projectRoot))
	if err != nil {
		return "", "", "", err
	}
	projectKey, err := contract.SHA256(struct {
		ProjectRoot string `json:"project_root"`
	}{ProjectRoot: absRoot})
	if err != nil {
		return "", "", "", err
	}
	return home, absRoot, projectKey, nil
}
