package cli

import (
	"testing"

	"reasonix/internal/event"
)

func TestAIPCLIProfileBuildOptionsAlwaysEnableTurnHost(t *testing.T) {
	opts := cliProfileBuildOptions("provider/model", 0, false, event.Discard, "balanced", cliBuildOverrides{})
	if !opts.ForceNativeAIP {
		t.Fatal("AIP CLI controller build did not enable the native AIP TurnHost")
	}
}
