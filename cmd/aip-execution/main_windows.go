//go:build windows

package main

import (
	"context"
	"os"

	"reasonix/internal/aip/execution/native"
)

func main() {
	if len(os.Args) != 3 {
		os.Exit(2)
	}
	pipe, err := native.OpenWorkerPipes(os.Args[1], os.Args[2])
	if err != nil {
		os.Exit(1)
	}
	if err := native.Serve(context.Background(), pipe); err != nil {
		os.Exit(1)
	}
}
