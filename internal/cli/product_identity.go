package cli

import "strings"

const aipRemoteRuntimeDisabled = "AIP Alpha.5 does not invoke the upstream remote runtime; remote workspaces are disabled in this release"

func aipProductSurfaceEnabled() bool {
	// This branch is the AIP product, not a Reasonix compatibility build.
	// Keep the module/import identity internal while every released CLI surface
	// has one stable product identity without an environment-variable fallback.
	return true
}

func assistantProductName() string {
	return "AIP"
}

func cliCommandName() string {
	return "aip"
}

func cliBannerProductName() string {
	return "AIP"
}

// productSurfaceText projects inherited translations onto the released AIP
// surface. The internal module and legacy importer deliberately retain their
// upstream identifiers; user-visible CLI text must not expose that boundary.
func productSurfaceText(text string) string {
	return strings.NewReplacer(
		".reasonix", ".aip",
		"Reasonix", "AIP",
		"reasonix", "aip",
	).Replace(text)
}
