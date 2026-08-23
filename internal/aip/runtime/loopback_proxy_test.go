package runtime

import (
	"reflect"
	"strings"
	"testing"
)

func TestRuntimeCommandEnvironmentAddsScopedLoopbackBypassForWSL(t *testing.T) {
	base := []string{
		"HTTP_PROXY=http://proxy.example:8080",
		"NO_PROXY=corp.internal",
		"WSLENV=PATH/p:OLD/u",
	}
	env, bypass := runtimeCommandEnvironment(base, CommandSpec{
		Command: `wsl.exe -- bash -lc "python probe.py --server http://127.0.0.1:23432 --fallback localhost"`,
	})

	if want := []string{"127.0.0.1", "localhost"}; !reflect.DeepEqual(bypass, want) {
		t.Fatalf("bypass = %#v, want %#v", bypass, want)
	}
	if got := environmentValue(env, "NO_PROXY"); got != "127.0.0.1,corp.internal,localhost" {
		t.Fatalf("NO_PROXY = %q", got)
	}
	if got := environmentValue(env, "WSLENV"); got != "PATH/p:OLD/u:NO_PROXY/u" {
		t.Fatalf("WSLENV = %q", got)
	}
	if got := environmentValue(base, "NO_PROXY"); got != "corp.internal" {
		t.Fatalf("input environment mutated: NO_PROXY = %q", got)
	}
}

func TestRuntimeCommandEnvironmentDoesNotAlterRemoteCommandProxy(t *testing.T) {
	base := []string{"HTTP_PROXY=http://proxy.example:8080", "NO_PROXY=corp.internal"}
	env, bypass := runtimeCommandEnvironment(base, CommandSpec{Command: "python verify.py --endpoint https://example.com"})
	if len(bypass) != 0 {
		t.Fatalf("remote command received loopback bypass: %#v", bypass)
	}
	if !reflect.DeepEqual(env, base) {
		t.Fatalf("remote environment changed:\n got %#v\nwant %#v", env, base)
	}
	if endpoints := loopbackEndpointsForCommand(CommandSpec{Command: "python localhosted.py"}); len(endpoints) != 0 {
		t.Fatalf("non-endpoint token triggered bypass: %#v", endpoints)
	}
}

func TestPublicCommandResultsExposeOnlyLoopbackBypassReceipt(t *testing.T) {
	public := publicCommandResults([]CommandResult{{
		ID: "probe", Stdout: "ok", Stderr: "", LoopbackProxyBypass: []string{"127.0.0.1", "localhost"},
	}})
	if len(public) != 1 || !reflect.DeepEqual(public[0].LoopbackProxyBypass, []string{"127.0.0.1", "localhost"}) {
		t.Fatalf("public proxy receipt = %#v", public)
	}
	if strings.Contains(strings.Join(public[0].LoopbackProxyBypass, ","), "proxy.example") {
		t.Fatalf("public receipt exposed a proxy detail: %#v", public[0])
	}
}

func environmentValue(env []string, key string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(name, key) {
			return value
		}
	}
	return ""
}
