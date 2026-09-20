package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/model"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

type repeatedStrings []string

func (values *repeatedStrings) String() string { return strings.Join(*values, ",") }
func (values *repeatedStrings) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("value cannot be empty")
	}
	*values = append(*values, value)
	return nil
}

func runProductTurn(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aip run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	configPath := flags.String("config", "", "AIP model configuration")
	stateRoot := flags.String("state-root", "", "AIP state directory")
	candidateRoot := flags.String("candidate-root", "", "AIP candidate directory")
	workspace := flags.String("workspace", "", "task workspace (default: current directory)")
	conversationID := flags.String("conversation", "", "existing or new AIP conversation ID")
	requestID := flags.String("request", "", "idempotent request ID")
	modelRef := flags.String("model", "", "configured model reference")
	effort := flags.String("effort", "", "model effort override")
	authorityProfile := flags.String("authority", string(authority.Auto), "authority profile: protected | auto | full-access")
	network := flags.Bool("network", false, "allow network use for this task")
	jsonOutput := flags.Bool("json", false, "emit the typed AIP receipt as JSON")
	confirm := flags.String("confirm", "", "confirm an AIP understanding ID")
	replyTo := flags.String("reply-to", "", "reply to an earlier AIP turn ID")
	continueRun := flags.String("continue-run", "", "continue a paused AIP Run")
	var inputPaths repeatedStrings
	var accessRoots repeatedStrings
	flags.Var(&inputPaths, "input", "explicit task input file (repeatable)")
	flags.Var(&accessRoots, "access-root", "additional full-access write root (repeatable)")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}

	root, err := resolveWorkspace(*workspace)
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	if strings.TrimSpace(*configPath) == "" {
		*configPath = config.SourcePathForRoot(root)
	}
	if strings.TrimSpace(*configPath) == "" {
		fmt.Fprintln(stderr, "AIP: no model configuration is available; use --config")
		return 1
	}
	if strings.TrimSpace(*stateRoot) == "" || strings.TrimSpace(*candidateRoot) == "" {
		home, homeErr := product.DefaultHome()
		if homeErr != nil {
			fmt.Fprintf(stderr, "AIP: %v\n", homeErr)
			return 1
		}
		layout, layoutErr := product.ResolveLayout(home)
		if layoutErr != nil {
			fmt.Fprintf(stderr, "AIP: %v\n", layoutErr)
			return 1
		}
		if strings.TrimSpace(*stateRoot) == "" {
			*stateRoot = layout.StateRoot
		}
		if strings.TrimSpace(*candidateRoot) == "" {
			*candidateRoot = layout.CandidateRoot
		}
	}

	selection, err := cliAuthoritySelection(*authorityProfile, *network, accessRoots)
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 2
	}
	modelSelection := provider.Selection{Ref: strings.TrimSpace(*modelRef)}
	if value := strings.TrimSpace(*effort); value != "" {
		modelSelection.Effort = &value
	}
	turnHost, err := aipapp.Compose(ctx, aipapp.Options{
		Models: &model.Options{
			ConfigPath: strings.TrimSpace(*configPath), Interaction: modelSelection, Execution: modelSelection,
		},
		StateRoot: strings.TrimSpace(*stateRoot), CandidateRoot: strings.TrimSpace(*candidateRoot),
	})
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	session, err := product.NewSession(product.SessionOptions{
		Host: turnHost, ConversationID: strings.TrimSpace(*conversationID), Workspace: root, Authority: selection,
	})
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}

	var receipt host.Receipt
	if runID := strings.TrimSpace(*continueRun); runID != "" {
		receipt, err = session.Continue(ctx, strings.TrimSpace(*requestID), runID)
	} else {
		prompt := strings.TrimSpace(strings.Join(flags.Args(), " "))
		if prompt == "" {
			data, readErr := io.ReadAll(stdin)
			if readErr != nil {
				fmt.Fprintf(stderr, "AIP: read prompt: %v\n", readErr)
				return 1
			}
			prompt = strings.TrimSpace(string(data))
		}
		if prompt == "" {
			fmt.Fprintln(stderr, "AIP: prompt is required")
			return 2
		}
		inputs := make([]work.InputSpec, 0, len(inputPaths))
		for _, path := range inputPaths {
			inputs = append(inputs, work.InputSpec{Path: path, DisplayName: filepath.Base(path)})
		}
		receipt, err = session.Submit(ctx, product.Turn{
			RequestID: strings.TrimSpace(*requestID), Text: prompt,
			ReplyToTurnID: strings.TrimSpace(*replyTo), ConfirmUnderstandingID: strings.TrimSpace(*confirm), Inputs: inputs,
		})
	}
	if err != nil {
		fmt.Fprintf(stderr, "AIP: %v\n", err)
		return 1
	}
	if *jsonOutput {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(receipt); err != nil {
			fmt.Fprintf(stderr, "AIP: encode result: %v\n", err)
			return 1
		}
	} else {
		printReceipt(stdout, receipt)
	}
	return receiptExitCode(receipt)
}

func resolveWorkspace(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		var err error
		path, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace must be a directory")
	}
	return filepath.Clean(absolute), nil
}

func cliAuthoritySelection(profile string, network bool, accessRoots []string) (authority.Selection, error) {
	selection := authority.Selection{Profile: authority.Profile(strings.TrimSpace(profile)), Network: network}
	switch selection.Profile {
	case authority.Protected, authority.Auto:
		if len(accessRoots) != 0 {
			return authority.Selection{}, fmt.Errorf("--access-root requires --authority full-access")
		}
	case authority.FullAccess:
		selection.AccessRoots = append([]string(nil), accessRoots...)
	default:
		return authority.Selection{}, fmt.Errorf("unknown authority profile %q", profile)
	}
	return selection, nil
}

func printReceipt(writer io.Writer, receipt host.Receipt) {
	message := strings.TrimSpace(receipt.Message)
	if receipt.View != nil && strings.TrimSpace(receipt.View.Summary) != "" {
		message = strings.TrimSpace(receipt.View.Summary)
	}
	if message != "" {
		fmt.Fprintln(writer, message)
	}
	if receipt.View != nil && strings.TrimSpace(receipt.View.RequiredNext) != "" {
		fmt.Fprintln(writer, receipt.View.RequiredNext)
	}
	if receipt.UnderstandingID != "" && receipt.RunID == "" {
		fmt.Fprintf(writer, "Understanding: %s\n", receipt.UnderstandingID)
	}
	if receipt.View != nil && strings.TrimSpace(receipt.View.Candidate) != "" {
		fmt.Fprintf(writer, "Candidate: %s\n", receipt.View.Candidate)
	}
}

func receiptExitCode(receipt host.Receipt) int {
	switch receipt.RunStatus {
	case work.RunFailed:
		return 1
	case work.RunCancelled:
		return 130
	default:
		return 0
	}
}
