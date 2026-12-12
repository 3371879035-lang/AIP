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

type productRuntimeFlags struct {
	configPath           *string
	stateRoot            *string
	candidateRoot        *string
	workspace            *string
	conversationID       *string
	modelRef             *string
	effort               *string
	authorityProfile     *string
	network              *bool
	verifyBeforeDelivery *bool
	accessRoots          repeatedStrings
}

func registerProductRuntimeFlags(flags *flag.FlagSet) *productRuntimeFlags {
	options := &productRuntimeFlags{
		configPath:           flags.String("config", "", "AIP model configuration"),
		stateRoot:            flags.String("state-root", "", "AIP state directory"),
		candidateRoot:        flags.String("candidate-root", "", "AIP candidate directory"),
		workspace:            flags.String("workspace", "", "task workspace (default: current directory)"),
		conversationID:       flags.String("conversation", "", "existing or new AIP conversation ID"),
		modelRef:             flags.String("model", "", "configured model reference"),
		effort:               flags.String("effort", "", "model effort override"),
		authorityProfile:     flags.String("authority", string(authority.Auto), "authority profile: protected | auto | full-access"),
		network:              flags.Bool("network", false, "allow network use for this task"),
		verifyBeforeDelivery: flags.Bool("verify", false, "request independent model inspection before delivery"),
	}
	flags.Var(&options.accessRoots, "access-root", "additional full-access write root (repeatable)")
	return options
}

func (options *productRuntimeFlags) open(ctx context.Context) (*product.Session, error) {
	root, err := resolveWorkspace(*options.workspace)
	if err != nil {
		return nil, err
	}
	turnHost, err := options.compose(ctx, root)
	if err != nil {
		return nil, err
	}
	selection, err := cliAuthoritySelection(*options.authorityProfile, *options.network, options.accessRoots)
	if err != nil {
		return nil, err
	}
	return product.NewSession(product.SessionOptions{
		Host: turnHost, ConversationID: strings.TrimSpace(*options.conversationID), Workspace: root, Authority: selection,
	})
}

func (options *productRuntimeFlags) compose(ctx context.Context, root string) (*host.TurnHost, error) {
	modelOptions, err := productModelOptions(root, *options.configPath)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(*options.stateRoot) == "" || strings.TrimSpace(*options.candidateRoot) == "" {
		home, err := product.DefaultHome()
		if err != nil {
			return nil, err
		}
		layout, err := product.ResolveLayout(home)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(*options.stateRoot) == "" {
			*options.stateRoot = layout.StateRoot
		}
		if strings.TrimSpace(*options.candidateRoot) == "" {
			*options.candidateRoot = layout.CandidateRoot
		}
	}
	modelSelection := provider.Selection{Ref: strings.TrimSpace(*options.modelRef)}
	if value := strings.TrimSpace(*options.effort); value != "" {
		modelSelection.Effort = &value
	}
	modelOptions.Interaction = modelSelection
	modelOptions.Execution = modelSelection
	return aipapp.Compose(ctx, aipapp.Options{
		Models:               modelOptions,
		VerifyBeforeDelivery: *options.verifyBeforeDelivery,
		StateRoot:            strings.TrimSpace(*options.stateRoot), CandidateRoot: strings.TrimSpace(*options.candidateRoot),
	})
}

func (options *productRuntimeFlags) forSession(workspace, conversationID string) *productRuntimeFlags {
	configPath := *options.configPath
	stateRoot := *options.stateRoot
	candidateRoot := *options.candidateRoot
	modelRef := *options.modelRef
	effort := *options.effort
	authorityProfile := *options.authorityProfile
	network := *options.network
	return &productRuntimeFlags{
		configPath: &configPath, stateRoot: &stateRoot, candidateRoot: &candidateRoot,
		workspace: &workspace, conversationID: &conversationID, modelRef: &modelRef,
		effort: &effort, authorityProfile: &authorityProfile, network: &network,
		accessRoots: append(repeatedStrings(nil), options.accessRoots...),
	}
}

func productModelOptions(workspace, explicitPath string) (*model.Options, error) {
	if path := strings.TrimSpace(explicitPath); path != "" {
		return &model.Options{ConfigPath: path}, nil
	}
	cfg, err := config.LoadForRootReadOnly(workspace)
	if err != nil {
		return nil, fmt.Errorf("load AIP model configuration: %w", err)
	}
	return &model.Options{Config: cfg}, nil
}

func runProductTurn(ctx context.Context, arguments []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aip run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	runtimeOptions := registerProductRuntimeFlags(flags)
	requestID := flags.String("request", "", "idempotent request ID")
	jsonOutput := flags.Bool("json", false, "emit the typed AIP receipt as JSON")
	confirm := flags.String("confirm", "", "confirm an AIP understanding ID")
	replyTo := flags.String("reply-to", "", "reply to an earlier AIP turn ID")
	continueRun := flags.String("continue-run", "", "continue a paused AIP Run")
	var inputPaths repeatedStrings
	flags.Var(&inputPaths, "input", "explicit task input file (repeatable)")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	session, err := runtimeOptions.open(ctx)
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
	if receipt.View != nil && strings.TrimSpace(receipt.View.Report) != "" {
		fmt.Fprintf(writer, "Model report (not verification):\n%s\n\nCurrent result:\n", receipt.View.Report)
	}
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
	if receipt.View != nil && receipt.View.Lesson != "" {
		fmt.Fprintln(writer, "Lesson to consider (not saved):", receipt.View.Lesson)
	}
	if receipt.RunStatus != "" {
		fmt.Fprintf(writer, "Run: %s\n", receipt.RunStatus)
	}
	if receipt.Verification != "" {
		fmt.Fprintf(writer, "Verification: %s\n", receipt.Verification)
	}
	if receipt.Delivery != "" {
		fmt.Fprintf(writer, "Delivery: %s\n", receipt.Delivery)
	}
	if receipt.View != nil {
		for _, limit := range receipt.View.Limits {
			fmt.Fprintf(writer, "Verification limit: %s\n", limit)
		}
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
