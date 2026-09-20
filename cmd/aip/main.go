package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/model"
)

var (
	version  = "dev"
	revision = "unknown"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(arguments) == 0 {
		printHelp(stderr)
		return 2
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
	default:
		fmt.Fprintf(stderr, "unknown AIP command %q\n", arguments[0])
		printHelp(stderr)
		return 2
	}
}

func runServe(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aip serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "", "explicit AIP model configuration")
	stateRoot := flags.String("state-root", "", "AIP state directory")
	candidateRoot := flags.String("candidate-root", "", "AIP candidate directory")
	interactionModel := flags.String("interaction-model", "", "optional interaction model reference")
	executionModel := flags.String("execution-model", "", "optional execution model reference")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *configPath == "" || *stateRoot == "" || *candidateRoot == "" {
		fmt.Fprintln(stderr, "aip serve requires --config, --state-root, and --candidate-root")
		return 2
	}
	turnHost, err := aipapp.Compose(ctx, aipapp.Options{
		Models: &model.Options{
			ConfigPath:  *configPath,
			Interaction: modelSelection(*interactionModel),
			Execution:   modelSelection(*executionModel),
		},
		StateRoot: *stateRoot, CandidateRoot: *candidateRoot,
	})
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
	fmt.Fprintln(output, "AIP development command")
	fmt.Fprintln(output, "usage:")
	fmt.Fprintln(output, "  aip version")
	fmt.Fprintln(output, "  aip run [flags] PROMPT")
	fmt.Fprintln(output, "  aip chat [flags]")
	fmt.Fprintln(output, "  aip serve --config PATH --state-root PATH --candidate-root PATH")
	fmt.Fprintln(output, "serve reads and writes newline-delimited JSON on stdin/stdout.")
}
