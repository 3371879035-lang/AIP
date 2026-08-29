//go:build aipdev

// Command aip-smoke runs development-only deterministic AIP evaluators.
package main

import (
	"fmt"
	"os"

	"reasonix/internal/aipcli"
	"reasonix/internal/config"

	_ "reasonix/internal/provider/anthropic"
	_ "reasonix/internal/provider/openai"
	_ "reasonix/internal/tool/builtin"
)

var version = "dev"

func main() {
	if err := config.ConfigureAIPProcessDefaults(); err != nil {
		fmt.Fprintln(os.Stderr, "aip-smoke:", err)
		os.Exit(1)
	}
	os.Exit(aipcli.RunDevelopment(os.Args[1:], version, aipcli.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}))
}
