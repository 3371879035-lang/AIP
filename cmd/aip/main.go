package main

import (
	"fmt"
	"io"
	"os"
)

const version = "clean-core-first-slice"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(arguments []string, stdout, stderr io.Writer) int {
	if len(arguments) == 1 {
		switch arguments[0] {
		case "version", "--version", "-v":
			fmt.Fprintln(stdout, version)
			return 0
		case "help", "--help", "-h":
			fmt.Fprintln(stdout, "aip [help|version]")
			fmt.Fprintln(stdout, "Development-only Clean Core composition; it does not replace an installed AIP release.")
			return 0
		}
	}
	fmt.Fprintln(stderr, "AIP Clean Core is a development slice, not a complete product launcher.")
	return 2
}
