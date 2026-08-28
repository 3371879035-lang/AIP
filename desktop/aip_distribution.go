package main

import "strings"

const (
	aipProductName     = "AIP"
	aipProductSubtitle = "人-AI协作编程工具"
)

// aipCompetitionBuild is set to true only in an AIP release build. Keeping the
// switch at the distribution boundary lets the upstream-compatible development
// build retain its existing updater tests without allowing an AIP portable
// build to impersonate an official Reasonix release.
var aipCompetitionBuild = "false"

func aipCompetitionBuildEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(aipCompetitionBuild)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func desktopProductName() string {
	if aipCompetitionBuildEnabled() {
		return aipProductName
	}
	return "Reasonix"
}

func aipCompetitionDesktopAppearance(theme, style, rawTheme, rawStyle string) (string, string) {
	if !aipCompetitionBuildEnabled() {
		return theme, style
	}
	if strings.TrimSpace(rawTheme) == "" {
		theme = "dark"
	}
	if strings.TrimSpace(rawStyle) == "" {
		style = "carbon"
	}
	return theme, style
}
