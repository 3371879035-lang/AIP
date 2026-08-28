// Command aip starts the AIP 人-AI协作编程工具 command surface.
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
		fmt.Fprintln(os.Stderr, "aip:", err)
		os.Exit(1)
	}
	_ = os.Setenv("AIP_PRODUCT_SURFACE", "1")
	os.Exit(aipcli.Run(os.Args[1:], version, aipcli.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}))
}
