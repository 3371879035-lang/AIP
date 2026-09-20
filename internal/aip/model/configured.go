// Package model composes configured model transport capabilities for AIP.
// It does not create agents or interpret task, permission, or delivery policy.
package model

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"reasonix/internal/config"
	fileencoding "reasonix/internal/fileutil/encoding"
	"reasonix/internal/provider"
)

type Options struct {
	ConfigPath  string
	Config      *config.Config
	Interaction provider.Selection
	Execution   provider.Selection
}

// Configured reads one explicit configuration without migrations or implicit
// legacy credential files. api_key_env names resolve only from the caller's
// process environment; migrating credential storage is a separate boundary.
func Configured(options Options) (provider.Provider, provider.Provider, error) {
	if options.Config != nil {
		if strings.TrimSpace(options.ConfigPath) != "" {
			return nil, nil, fmt.Errorf("choose a loaded model configuration or a configuration path, not both")
		}
		cfg := *options.Config
		// AIP selections are already explicit. Desktop exposure aliases must not
		// retarget them, and the caller-owned snapshot must remain unchanged.
		cfg.Desktop.ProviderAccess = nil
		interaction, err := configuredSnapshotRole(&cfg, options.Interaction)
		if err != nil {
			return nil, nil, fmt.Errorf("interaction model: %w", err)
		}
		execution, err := configuredSnapshotRole(&cfg, options.Execution)
		if err != nil {
			return nil, nil, fmt.Errorf("execution model: %w", err)
		}
		return interaction, execution, nil
	}
	if strings.TrimSpace(options.ConfigPath) == "" {
		return nil, nil, fmt.Errorf("model configuration path is required")
	}
	path, err := filepath.Abs(options.ConfigPath)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("model configuration: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("model configuration must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read model configuration: %w", err)
	}
	// Decode the explicit snapshot, not the legacy product defaults/migrations.
	var cfg config.Config
	_, err = toml.Decode(string(fileencoding.DecodeToUTF8(data)), &cfg)
	if err != nil {
		// TOML parser errors can include source values, including inline secrets.
		return nil, nil, fmt.Errorf("model configuration could not be parsed; inspect the selected file locally")
	}
	// Legacy desktop exposure rules must not retarget an explicit AIP selection.
	cfg.Desktop.ProviderAccess = nil
	interaction, err := configuredRole(&cfg, options.Interaction)
	if err != nil {
		return nil, nil, fmt.Errorf("interaction model: %w", err)
	}
	execution, err := configuredRole(&cfg, options.Execution)
	if err != nil {
		return nil, nil, fmt.Errorf("execution model: %w", err)
	}
	return interaction, execution, nil
}

func configuredSnapshotRole(cfg *config.Config, selection provider.Selection) (provider.Provider, error) {
	entry, err := configuredEntry(cfg, selection)
	if err != nil {
		return nil, err
	}
	return newProviderWithCredentials(entry, cfg.NetworkProxySpec(), entry.APIKey(), entry.APIKeySourceLabel())
}

func configuredRole(cfg *config.Config, selection provider.Selection) (provider.Provider, error) {
	entry, err := configuredEntry(cfg, selection)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(os.Getenv(entry.APIKeyEnv))
	if entry.RequiresAPIKey() && key == "" {
		return nil, fmt.Errorf("selected model requires credential environment variable %q", entry.APIKeyEnv)
	}
	return newProviderWithCredentials(entry, cfg.NetworkProxySpec(), key, "process environment")
}

func configuredEntry(cfg *config.Config, selection provider.Selection) (*config.ProviderEntry, error) {
	ref := strings.TrimSpace(selection.Ref)
	if ref == "" {
		ref = cfg.DefaultModel
	}
	entry, ok := cfg.ResolveModel(ref)
	if !ok {
		return nil, fmt.Errorf("selected model %q is unavailable", ref)
	}
	if entry.Kind == "" || entry.BaseURL == "" || entry.Model == "" {
		return nil, fmt.Errorf("selected model requires provider kind, base_url and model")
	}
	if entry.APIKeyEnv != "" && !config.IsValidCredentialKey(entry.APIKeyEnv) {
		return nil, fmt.Errorf("selected model has an invalid api_key_env name")
	}
	if selection.Effort != nil {
		entry.Effort = *selection.Effort
	}
	return entry, nil
}
