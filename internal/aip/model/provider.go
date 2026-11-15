package model

import (
	"fmt"

	"reasonix/internal/config"
	"reasonix/internal/netclient"
	"reasonix/internal/provider"
	_ "reasonix/internal/provider/anthropic"
	_ "reasonix/internal/provider/openai"
	_ "reasonix/internal/provider/responses"
)

// NewProviderWithProxy is the configured transport constructor migrated from
// boot. Both unmigrated callers and AIP composition use this single implementation.
func NewProviderWithProxy(e *config.ProviderEntry, proxy netclient.ProxySpec) (provider.Provider, error) {
	if e == nil {
		return nil, fmt.Errorf("provider entry is required")
	}
	return newProviderWithCredentials(e, proxy, e.APIKey(), e.APIKeySourceLabel())
}

func newProviderWithCredentials(e *config.ProviderEntry, proxy netclient.ProxySpec, key, source string) (provider.Provider, error) {
	return provider.New(e.Kind, provider.Config{
		ContextWindow: e.ContextWindow,
		Name:          e.Name, BaseURL: e.BaseURL, Model: e.Model, APIKey: key,
		Extra: map[string]any{
			"api_key_env":           e.APIKeyEnv,
			"api_key_source":        source,
			"thinking":              e.Thinking,
			"effort":                config.EffectiveEffort(e),
			"supported_efforts":     e.SupportedEfforts,
			"reasoning_protocol":    config.ReasoningProtocolForEntry(e),
			"max_output_tokens":     e.MaxOutputTokens,
			"chat_url":              e.ChatURL,
			"headers":               e.Headers,
			"extra_body":            e.ExtraBody,
			"auth_header":           e.AuthHeader,
			"proxy_spec":            proxy,
			"vision":                config.EffectiveVision(e),
			"vision_model_explicit": config.ExplicitModelVision(e),
			"vision_detail":         e.VisionDetail,
			"web_search":            e.WebSearch,
			"mode":                  e.ResponsesMode,
			// Nil preserves the Responses provider's endpoint-specific default.
			"stateful": e.ResponsesStateful,
		},
	})
}
