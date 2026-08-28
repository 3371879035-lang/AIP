package main

import (
	"errors"
	"testing"

	"reasonix/internal/config"
)

func TestAIPCompetitionBuildDisablesOfficialUpdater(t *testing.T) {
	previous := aipCompetitionBuild
	aipCompetitionBuild = "true"
	t.Cleanup(func() { aipCompetitionBuild = previous })

	app := &App{}
	info, err := app.CheckUpdate("stable")
	if err != nil {
		t.Fatal(err)
	}
	if info.Available || info.CanSelfUpdate || !info.ManualOnly || info.DownloadURL != "" {
		t.Fatalf("AIP update info still exposes the upstream service: %+v", info)
	}
	if !errors.Is(app.ApplyUpdateRequest("stable", "v1.0.0", "request-1"), errAIPOfficialUpdatesDisabled) {
		t.Fatal("AIP build accepted an official updater request")
	}
}

func TestAIPCompetitionBuildDefaultsToCyanBlackAppearance(t *testing.T) {
	previous := aipCompetitionBuild
	aipCompetitionBuild = "true"
	t.Cleanup(func() { aipCompetitionBuild = previous })

	view := desktopStartupSettingsFromConfig(config.Default())
	if view.DesktopTheme != "dark" || view.DesktopThemeStyle != "carbon" {
		t.Fatalf("AIP default appearance = %q/%q, want dark/carbon", view.DesktopTheme, view.DesktopThemeStyle)
	}

	cfg := config.Default()
	cfg.Desktop.Theme = "light"
	cfg.Desktop.ThemeStyle = "slate"
	view = desktopStartupSettingsFromConfig(cfg)
	if view.DesktopTheme != "light" || view.DesktopThemeStyle != "slate" {
		t.Fatalf("explicit appearance = %q/%q, want light/slate", view.DesktopTheme, view.DesktopThemeStyle)
	}
}

func TestDesktopProductNameFollowsDistribution(t *testing.T) {
	previous := aipCompetitionBuild
	t.Cleanup(func() { aipCompetitionBuild = previous })

	aipCompetitionBuild = "false"
	if got := desktopProductName(); got != "Reasonix" {
		t.Fatalf("upstream product name = %q, want Reasonix", got)
	}
	aipCompetitionBuild = "true"
	if got := desktopProductName(); got != "AIP" {
		t.Fatalf("AIP product name = %q, want AIP", got)
	}
}
