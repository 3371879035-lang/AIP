package aipcli

import (
	"fmt"
	"strings"

	"reasonix/internal/config"
)

type semanticModelIdentity struct {
	Provider string
	Model    string
	Endpoint string
}

func configuredModelIdentity(cfg *config.Config, modelRef, caller string) (semanticModelIdentity, error) {
	if cfg == nil {
		return semanticModelIdentity{}, fmt.Errorf("%s model identity requires AIP config", caller)
	}
	entry, ok := cfg.ResolveModel(strings.TrimSpace(modelRef))
	if !ok {
		return semanticModelIdentity{}, fmt.Errorf("%s model %q is not configured", caller, modelRef)
	}
	endpoint := strings.TrimSpace(entry.ChatURL)
	if endpoint == "" {
		endpoint = strings.TrimSpace(entry.BaseURL)
	}
	return semanticModelIdentity{Provider: entry.Name, Model: entry.Model, Endpoint: endpoint}, nil
}
