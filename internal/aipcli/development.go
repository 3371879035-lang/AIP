//go:build aipdev

package aipcli

import (
	"context"
	"fmt"
	"os"
	"strings"

	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/sandbox"
)

// RunDevelopment exposes deterministic evaluators only to binaries built with
// the aipdev tag. The public aip dispatcher never calls this function.
func RunDevelopment(args []string, version string, streams IO) int {
	streams = normalizeIO(streams)
	sandbox.RegisterHelperDispatch()
	if len(args) > 0 && args[0] == sandbox.WindowsHelperCommand {
		return sandbox.RunWindowsSandboxHelper(args[1:], os.Stdin, os.Stdout, os.Stderr)
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		developmentUsage(streams.Out)
		return 0
	}
	if args[0] == "version" || args[0] == "--version" || args[0] == "-v" {
		fmt.Fprintln(streams.Out, "aip-smoke", version)
		return 0
	}
	home, err := aipruntime.ConfigureProcessHome()
	if err != nil {
		fmt.Fprintln(streams.Err, "aip-smoke:", err)
		return 1
	}
	switch strings.TrimSpace(args[0]) {
	case "smoke":
		options, code := parseSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runNativeSmoke(context.Background(), home, options, streams)
	case "behavior-smoke":
		options, code := parseBehaviorSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runBehaviorSmoke(context.Background(), home, options, streams)
	case "semantic-smoke":
		options, code := parseSemanticSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runSemanticSmoke(context.Background(), home, options, streams)
	case "corpus-smoke":
		options, code := parseCorpusSmokeOptions(args[1:], streams.Err)
		if code != 0 {
			return code
		}
		return runCorpusSmoke(context.Background(), home, options, streams)
	default:
		fmt.Fprintf(streams.Err, "aip-smoke: unknown development command %q\n", args[0])
		developmentUsage(streams.Err)
		return 2
	}
}

func developmentUsage(out interface{ Write([]byte) (int, error) }) {
	fmt.Fprintln(out, `AIP development evaluators

Usage:
  aip-smoke smoke <004|005|006> [flags]
  aip-smoke behavior-smoke <case> [developer flags]
  aip-smoke semantic-smoke file-advisor --profile expert|guided|foundational
  aip-smoke corpus-smoke <case-id> [developer flags]`)
}
