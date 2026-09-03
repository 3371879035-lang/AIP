package host_test

import (
	"testing"

	"reasonix/internal/aip/host"
)

func TestNewRequiresExplicitOwnersAndPorts(t *testing.T) {
	if _, err := host.New(host.Dependencies{}); err == nil {
		t.Fatal("TurnHost accepted missing owners and ports")
	}
}
