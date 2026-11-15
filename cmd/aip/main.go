package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
)

var (
	version  = "dev"
	revision = "unknown"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(arguments) == 0 {
		return runProductChat(ctx, nil, stdin, stdout, stderr)
	}
	switch arguments[0] {
	case "help", "--help", "-h":
		printHelp(stdout)
		return 0
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "AIP %s (%s)\n", version, revision)
		return 0
	case "serve":
		return runServe(ctx, arguments[1:], stdin, stdout, stderr)
	case "run":
		return runProductTurn(ctx, arguments[1:], stdin, stdout, stderr)
	case "chat":
		return runProductChat(ctx, arguments[1:], stdin, stdout, stderr)
	case "acp":
		return runACP(ctx, arguments[1:], stdin, stdout, stderr)
	case "remote":
		return runRemote(ctx, arguments[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown AIP command %q\n", arguments[0])
		printHelp(stderr)
		return 2
	}
}

func runServe(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := newFlagSet("aip serve", stderr)
	runtimeOptions := registerProductRuntimeFlags(flags)
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(stderr, "aip serve accepts flags only")
		return 2
	}
	root, err := resolveWorkspace(*runtimeOptions.workspace)
	if err != nil {
		fmt.Fprintf(stderr, "start AIP: %v\n", err)
		return 1
	}
	turnHost, err := runtimeOptions.compose(ctx, root)
	if err != nil {
		fmt.Fprintf(stderr, "start AIP: %v\n", err)
		return 1
	}
	if err := serveNDJSON(ctx, turnHost, stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "serve AIP: %v\n", err)
		return 1
	}
	return 0
}

func printHelp(output io.Writer) {
	fmt.Fprintln(output, "AIP")
	fmt.Fprintln(output, "usage:")
	fmt.Fprintln(output, "  aip                         start a conversation")
	fmt.Fprintln(output, "  aip version")
	fmt.Fprintln(output, "  aip run [flags] PROMPT")
	fmt.Fprintln(output, "  aip chat [flags]")
	fmt.Fprintln(output, "  aip acp [flags]")
	fmt.Fprintln(output, "  aip remote [flags] HOST")
	fmt.Fprintln(output, "  aip serve [flags]")
	fmt.Fprintln(output, "serve reads and writes newline-delimited JSON on stdin/stdout.")
}
