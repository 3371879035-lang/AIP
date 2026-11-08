package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"reasonix/internal/config"
)

func TestDesktopModelSettingsPreserveConfigAndUseStoredKey(t *testing.T) {
	var received bool
	app, _, _ := configuredDesktopFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "updated-model" || r.Header.Get("Authorization") != "Bearer fictional-new-key" {
			t.Errorf("saved settings did not reach provider: model=%q, error=%v", request.Model, err)
		}
		received = true
		desktopStream(w, "aip_submit_turn", `{"disposition":"chat","message":"Configured model replied."}`, "")
	})
	cfg, err := config.LoadUserConfigReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := cfg.Provider("fixture")
	entry.Thinking = "enabled"
	entry.Headers = map[string]string{"x-fixture": "keep"}
	if err := cfg.SaveTo(config.UserConfigPath()); err != nil {
		t.Fatal(err)
	}
	input := ProviderSettings{Name: entry.Name, Kind: entry.Kind, BaseURL: entry.BaseURL, Models: []string{"updated-model"}, APIKey: "fictional-new-key", Default: true}
	if err := app.SaveModelSettings(input); err != nil {
		t.Fatal(err)
	}
	input.APIKey = ""
	if err := app.SaveModelSettings(input); err != nil {
		t.Fatal(err)
	}
	settings, err := app.ModelSettings()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(settings)
	if strings.Contains(string(data), "fictional-new-key") {
		t.Fatal("settings response exposed stored key")
	}
	cfg, err = config.LoadUserConfigReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := cfg.Provider("fixture")
	if saved.Thinking != "enabled" || saved.Headers["x-fixture"] != "keep" || saved.APIKey() != "fictional-new-key" {
		t.Fatal("saving settings lost existing fields or blank key replaced stored credential")
	}
	configData, err := os.ReadFile(config.UserConfigPath())
	if err != nil || strings.Contains(string(configData), "fictional-new-key") {
		t.Fatal("key leaked into config TOML")
	}
	if _, err := app.CreateSession(SessionRequest{SessionID: "configured"}); err != nil {
		t.Fatal(err)
	}
	reply, err := app.Submit("configured", SubmitRequest{Text: "Say hello."})
	if err != nil || !received || reply.RunID != "" || reply.Message != "Configured model replied." {
		t.Fatalf("configured conversation: %+v, %v", reply, err)
	}
}

func TestDesktopModelSettingsNewProviderAndInvalidInput(t *testing.T) {
	t.Setenv("REASONIX_HOME", t.TempDir())
	app := &App{}
	input := ProviderSettings{Name: "local", Kind: "openai", BaseURL: "http://127.0.0.1:1234/v1", Models: []string{"custom-model"}, APIKey: "fictional-local-key", Default: true}
	if err := app.SaveModelSettings(input); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadUserConfigReadOnly()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.Provider("local")
	if !ok || !config.IsValidCredentialKey(entry.APIKeyEnv) || entry.APIKey() != input.APIKey || cfg.DefaultModel != "local" {
		t.Fatal("new provider not saved using existing credential store")
	}
	before, _ := os.ReadFile(config.UserConfigPath())
	input.Models = nil
	if err := app.SaveModelSettings(input); err == nil {
		t.Fatal("missing model was accepted")
	}
	after, _ := os.ReadFile(config.UserConfigPath())
	if string(before) != string(after) {
		t.Fatal("invalid edit changed configuration")
	}
}
