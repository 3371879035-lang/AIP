package main

import (
	"errors"
	"strings"
)

var errAIPRemoteRuntimeDisabled = errors.New("AIP Alpha.5 does not invoke the upstream remote runtime; remote workspaces are disabled in this release")

const (
	aipProductName     = "AIP"
	aipProductSubtitle = "人-AI协作编程工具"
)

func desktopProductName() string {
	return aipProductName
}

// aipDesktopAppearance keeps the visible product in the cyan-black AIP
// direction while preserving an explicit user choice from Settings.
func aipDesktopAppearance(theme, style, rawTheme, rawStyle string) (string, string) {
	if strings.TrimSpace(rawTheme) == "" {
		theme = "dark"
	}
	if strings.TrimSpace(rawStyle) == "" {
		style = "carbon"
	}
	return theme, style
}
