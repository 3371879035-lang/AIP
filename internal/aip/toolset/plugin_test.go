package toolset_test

import (
	"testing"
	"time"

	"reasonix/internal/aip/toolset"
	"reasonix/internal/config"
)

func TestPluginConfigurationIsTransportDataNotAuthorization(t *testing.T) {
	t.Setenv("AIP_PLUGIN_TEST_VALUE", "expanded")
	entry := config.PluginEntry{Name: "example", Command: "program", Args: []string{"${AIP_PLUGIN_TEST_VALUE}"}, StartupTimeoutSeconds: 4, ToolTimeoutSeconds: map[string]int{"call": 7}}
	spec := toolset.PluginSpec(entry, t.TempDir(), time.Second, 2*time.Second)
	if spec.Authorized || spec.RequireLaunchApproval || spec.LaunchManager != nil || spec.ProcessMode != "" {
		t.Fatalf("transport mapping granted policy: %+v", spec)
	}
	if spec.Args[0] != "expanded" || entry.Args[0] != "${AIP_PLUGIN_TEST_VALUE}" || spec.StartupTimeout != 4*time.Second || spec.ToolTimeouts["call"] != 7*time.Second {
		t.Fatalf("transport mapping lost configuration: %+v", spec)
	}
}

func TestEmptyPluginMapsAreSnapshots(t *testing.T) {
	entry := config.PluginEntry{Env: map[string]string{}, Headers: map[string]string{}}
	spec := toolset.PluginSpec(entry, "", 0, 0)
	entry.Env["LATE_VALUE"] = "must not reach process"
	entry.Headers["Authorization"] = "must not reach transport"
	if len(spec.Env) != 0 || len(spec.Headers) != 0 {
		t.Fatal("empty maps stayed owned by the caller")
	}
}
