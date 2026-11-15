//go:build !windows

package app

import "reasonix/internal/aip/toolset"

func configuredBoundary(string) (toolset.Boundary, error) { return nil, nil }
