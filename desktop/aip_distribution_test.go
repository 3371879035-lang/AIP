package main

import (
	"errors"
	"testing"

	"reasonix/internal/config"
)

func TestAIPDisablesOfficialUpdater(t *testing.T) {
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

func TestAIPDefaultsToCyanBlackAppearance(t *testing.T) {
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

func TestDesktopProductNameIsAIP(t *testing.T) {
	if got := desktopProductName(); got != "AIP" {
		t.Fatalf("AIP product name = %q, want AIP", got)
	}
}

func TestAIPDesktopDoesNotInvokeUpstreamRemoteRuntime(t *testing.T) {
	app := &App{}
	if !errors.Is(app.ConnectRemoteHost("example"), errAIPRemoteRuntimeDisabled) {
		t.Fatal("AIP desktop accepted an upstream remote-runtime connection")
	}
	if !errors.Is(app.EnsureRemoteServer("example", "/workspace"), errAIPRemoteRuntimeDisabled) {
		t.Fatal("AIP desktop accepted an upstream remote server request")
	}
	if !errors.Is(app.OpenRemoteWorkspace("example", "/workspace"), errAIPRemoteRuntimeDisabled) {
		t.Fatal("AIP desktop accepted an upstream remote workbench request")
	}
}
