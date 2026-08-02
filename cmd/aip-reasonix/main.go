// Command aip-reasonix is the AIP-native Reasonix distribution.
package main

import (
	"os"

	"reasonix/internal/aipcli"

	_ "reasonix/internal/provider/anthropic"
	_ "reasonix/internal/provider/openai"
	_ "reasonix/internal/tool/builtin"
)

var version = "dev"

func main() {
	os.Exit(aipcli.Run(os.Args[1:], version, aipcli.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}))
}
