// Package app is the importable AIP product composition root. It assembles
// capabilities under AIP owners without constructing the legacy Controller.
package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/model"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/toolset"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

type Options struct {
	// NativeAccessToken is borrowed for the Host lifetime. Provisioning owns it;
	// it is not persisted, disclosed, or inferred from a model request.
	NativeAccessToken    uintptr          `json:"-"`
	ToolBoundary         toolset.Boundary `json:"-"`
	Models               *model.Options
	InteractionProvider  provider.Provider
	ExecutionProvider    provider.Provider
	VerificationProvider provider.Provider
	VerifyBeforeDelivery bool // Opt-in; ordinary work is delivered as unverified.
	ExecutionTools       []string
	ExecutionPlugins     []config.PluginEntry
	Harness              outcome.Harness
	StateRoot            string
	CandidateRoot        string
	Clock                host.Clock
	IDs                  host.IDSource
}

func Compose(ctx context.Context, options Options) (*host.TurnHost, error) {
	if ctx == nil {
		return nil, fmt.Errorf("composition context is required")
	}
	if options.Models != nil {
		if options.InteractionProvider != nil || options.ExecutionProvider != nil {
			return nil, fmt.Errorf("choose configured models or explicit Providers, not both")
		}
		var err error
		var configuration *config.Config
		options.InteractionProvider, options.ExecutionProvider, configuration, err = model.ConfiguredWithSource(*options.Models)
		if err != nil {
			return nil, err
		}
		if options.ExecutionPlugins == nil {
			options.ExecutionPlugins = append([]config.PluginEntry(nil), configuration.Plugins...)
		}
	}
	if options.InteractionProvider == nil || options.ExecutionProvider == nil {
		return nil, fmt.Errorf("interaction and execution providers are required")
	}
	if options.Clock == nil {
		options.Clock = systemClock{}
	}
	if options.IDs == nil {
		options.IDs = randomIDs{}
	}
	stateRoot, err := absoluteRoot("state", options.StateRoot)
	if err != nil {
		return nil, err
	}
	candidateRoot, err := absoluteRoot("candidate", options.CandidateRoot)
	if err != nil {
		return nil, err
	}
	if options.ToolBoundary == nil && options.NativeAccessToken == 0 {
		options.ToolBoundary, err = configuredBoundary(stateRoot)
		if err != nil {
			return nil, err
		}
	}
	if options.Harness != nil && options.VerificationProvider != nil {
		return nil, fmt.Errorf("choose an explicit Harness or verification provider, not both")
	}
	inspectByDefault := options.VerifyBeforeDelivery || options.Harness != nil || options.VerificationProvider != nil
	if options.Harness == nil {
		verificationModel := options.VerificationProvider
		if verificationModel == nil {
			verificationModel = options.ExecutionProvider
		}
		var err error
		options.Harness, err = outcome.NewInspectionHarnessWithWorkspace(verificationModel, filepath.Join(stateRoot, "verification"))
		if err != nil {
			return nil, err
		}
	}
	if harness, ok := options.Harness.(*outcome.InspectionHarness); ok {
		bound := *harness
		bound.AccessToken = options.NativeAccessToken
		bound.ToolBoundary = options.ToolBoundary
		options.Harness = &bound
	}
	engine, err := execution.NewEngineWithPlugins(options.ExecutionProvider, options.ExecutionTools, options.ExecutionPlugins)
	if err != nil {
		return nil, err
	}
	engine.AccessToken = options.NativeAccessToken
	engine.ToolBoundary = options.ToolBoundary
	store := state.NewStore(stateRoot)
	workOwner, err := store.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		return nil, fmt.Errorf("load Work owner: %w", err)
	}
	authorityOwner, err := store.LoadOrCreateOwner(ctx, state.AuthorityOwner)
	if err != nil {
		return nil, fmt.Errorf("load Authority owner: %w", err)
	}
	outcomeOwner, err := store.LoadOrCreateOwner(ctx, state.OutcomeOwner)
	if err != nil {
		return nil, fmt.Errorf("load Outcome owner: %w", err)
	}
	workGovernor, err := work.NewGovernorWithOwner(workOwner)
	if err != nil {
		return nil, err
	}
	authorityGovernor, err := authority.NewGovernorWithOwner(authorityOwner)
	if err != nil {
		return nil, err
	}
	outcomeGovernor, err := outcome.NewGovernorWithOwner(outcomeOwner)
	if err != nil {
		return nil, err
	}
	diagnoser, err := diagnosis.NewProviderDiagnoser(options.ExecutionProvider)
	if err != nil {
		return nil, err
	}
	decider, err := interaction.NewPersistentProviderDecider(options.InteractionProvider, filepath.Join(stateRoot, "conversations"))
	if err != nil {
		return nil, fmt.Errorf("compose AIP conversation store: %w", err)
	}
	decider.AccessToken = options.NativeAccessToken
	decider.ToolBoundary = options.ToolBoundary
	eventJournal, err := host.NewEventJournal(filepath.Join(stateRoot, "events"))
	if err != nil {
		return nil, fmt.Errorf("compose AIP event journal: %w", err)
	}
	applyManager, err := outcome.NewApplyManager(stateRoot, store)
	if err != nil {
		return nil, fmt.Errorf("compose AIP Delivery application: %w", err)
	}
	turnHost, err := host.New(host.Dependencies{
		Decider: decider, Engine: engine, Diagnoser: diagnoser, Harness: options.Harness,
		InspectionOnDemand: !inspectByDefault,
		PrivateTextFilter:  recordauth.PrivateTextFilter(workOwner, authorityOwner, outcomeOwner),
		Store:              store, WorkGovernor: workGovernor,
		AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
		ApplyManager:  applyManager,
		CandidateRoot: candidateRoot, Clock: options.Clock, IDs: options.IDs,
		EventJournal: eventJournal,
	})
	if err != nil {
		return nil, err
	}
	if _, err := turnHost.RecoverInterruptedRuns(ctx); err != nil {
		return nil, fmt.Errorf("recover interrupted AIP work: %w", err)
	}
	return turnHost, nil
}

func absoluteRoot(kind, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%s root is required", kind)
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s root: %w", kind, err)
	}
	return filepath.Clean(root), nil
}
