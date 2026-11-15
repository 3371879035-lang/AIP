//go:build windows

package app

import (
	"fmt"
	"os"
	"path/filepath"

	"reasonix/internal/aip/execution/native"
	"reasonix/internal/aip/toolset"
)

func configuredBoundary(root string) (toolset.Boundary, error) {
	path := filepath.Join(root, "execution-identity.json")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		// Existing unprovisioned installs remain explicitly unisolated. This is
		// not a fallback for an invalid configured identity or a release claim.
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	config, err := native.LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("load configured execution identity: %w", err)
	}
	return config, nil
}
