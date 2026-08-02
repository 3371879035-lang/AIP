package native

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/observation"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
)

func (c *Coordinator) runtimeObservationBackends(root, request string) (map[string]observation.StartSpec, map[semantic.InteractionTarget]observation.RuntimeObserver, error) {
	if !aipruntime.RequestNeedsRuntimeObservation(request) {
		return nil, nil, nil
	}
	if len(c.ObservationStarts) > 0 {
		if len(c.Observers) == 0 {
			return nil, nil, errors.New("runtime observation starts were provided without observers")
		}
		return copyObservationStarts(c.ObservationStarts), c.Observers, nil
	}
	config, starts, err := aipruntime.LoadProjectObservationConfig(root)
	if err != nil {
		return nil, nil, err
	}
	if len(starts) == 0 {
		return nil, nil, errors.New("runtime-observation-unavailable: add trusted .aip/project.yaml observation_starts")
	}
	toolchains := strings.TrimSpace(c.ToolchainsDir)
	if toolchains == "" {
		toolchains = strings.TrimSpace(os.Getenv("AIP_TOOLCHAINS_HOME"))
	}
	if toolchains == "" {
		toolchains = filepath.Join(filepath.Dir(root), ".toolchains")
	}
	observers := map[semantic.InteractionTarget]observation.RuntimeObserver{}
	for _, item := range config.Starts {
		switch item.Target {
		case semantic.TargetWeb:
			if observers[semantic.TargetWeb] == nil {
				observers[semantic.TargetWeb] = observation.NewWebObserver(observation.WebOptions{Tool: observation.ToolSpec{
					Executable: observerBinary("AIP_PLAYWRIGHT_CLI_BIN", filepath.Join(toolchains, "playwright-cli-0.1.9", "node_modules", ".bin", "playwright-cli.cmd")),
					Version:    observation.PlaywrightCLIVersion,
				}})
			}
		case semantic.TargetWindows:
			if observers[semantic.TargetWindows] == nil {
				observers[semantic.TargetWindows] = observation.NewWindowsObserver(observation.WindowsOptions{Tool: observation.ToolSpec{
					Executable: observerBinary("AIP_WINAPP_CLI_BIN", filepath.Join(toolchains, "winappcli-0.3.1", "node_modules", ".bin", "winapp.cmd")),
					Version:    observation.WinappCLIVersion,
				}})
			}
		}
	}
	return starts, observers, nil
}

func observerBinary(environmentVariable, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(environmentVariable)); value != "" {
		return value
	}
	return fallback
}

func copyObservationStarts(input map[string]observation.StartSpec) map[string]observation.StartSpec {
	result := make(map[string]observation.StartSpec, len(input))
	for id, start := range input {
		start.Args = append([]string(nil), start.Args...)
		start.EvidencePaths = append([]string(nil), start.EvidencePaths...)
		if start.Env != nil {
			start.Env = map[string]string{}
			for key, value := range input[id].Env {
				start.Env[key] = value
			}
		}
		result[id] = start
	}
	return result
}
