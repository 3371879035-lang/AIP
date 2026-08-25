package main

import (
	"errors"
	"testing"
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
