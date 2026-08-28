package cli

import (
	"os"
	"strings"
)

func aipProductSurfaceEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AIP_PRODUCT_SURFACE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func assistantProductName() string {
	if aipProductSurfaceEnabled() {
		return "AIP"
	}
	return "Reasonix"
}

func cliCommandName() string {
	if aipProductSurfaceEnabled() {
		return "aip"
	}
	return "reasonix"
}

func cliBannerProductName() string {
	if aipProductSurfaceEnabled() {
		return "AIP"
	}
	return "reasonix"
}
