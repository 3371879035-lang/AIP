package main

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"reasonix/internal/config"
	"reasonix/internal/provider"
)

type ProviderSettings struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	BaseURL string   `json:"base_url"`
	Models  []string `json:"models"`
	HasKey  bool     `json:"has_key"`
	APIKey  string   `json:"api_key,omitempty"`
	Default bool     `json:"default"`
}

type ModelSettings struct {
	Providers []ProviderSettings `json:"providers"`
	Kinds     []string           `json:"kinds"`
}

func (app *App) ModelSettings() (ModelSettings, error) {
	cfg, err := config.LoadUserConfigReadOnly()
	if err != nil {
		return ModelSettings{}, err
	}
	result := ModelSettings{Kinds: provider.Kinds()}
	for _, p := range cfg.Providers {
		result.Providers = append(result.Providers, ProviderSettings{
			Name: p.Name, Kind: p.Kind, BaseURL: p.BaseURL, Models: p.ModelList(),
			HasKey: p.APIKey() != "", Default: config.ModelRefsProvider(cfg.DefaultModel, p.Name),
		})
	}
	return result, nil
}

func (app *App) SaveModelSettings(input ProviderSettings) error {
	input.Name = strings.TrimSpace(input.Name)
	input.Kind = strings.TrimSpace(input.Kind)
	input.BaseURL = strings.TrimSpace(input.BaseURL)
	if !slices.Contains(provider.Kinds(), input.Kind) {
		return fmt.Errorf("unsupported provider kind %q", input.Kind)
	}
	return config.EditUserConfigWithCredentials(func(cfg *config.Config) ([]config.CredentialChange, error) {
		entry := config.ProviderEntry{}
		if existing, ok := cfg.Provider(input.Name); ok {
			entry = *existing
		}
		entry.Name, entry.Kind, entry.BaseURL = input.Name, input.Kind, input.BaseURL
		entry.Model, entry.Models = "", input.Models
		if !slices.Contains(entry.Models, entry.Default) {
			entry.Default = ""
		}
		var changes []config.CredentialChange
		if key := strings.TrimSpace(input.APIKey); key != "" {
			if entry.APIKeyEnv == "" {
				sum := sha256.Sum256([]byte(entry.Name))
				entry.APIKeyEnv = fmt.Sprintf("AIP_MODEL_%X", sum[:8])
			}
			changes = append(changes, config.CredentialChange{Key: entry.APIKeyEnv, Value: key})
		}
		if err := cfg.UpsertProvider(entry); err != nil {
			return nil, err
		}
		if input.Default || cfg.DefaultModel == "" {
			if err := cfg.SetDefaultModel(entry.Name); err != nil {
				return nil, err
			}
		}
		return changes, nil
	})
}
