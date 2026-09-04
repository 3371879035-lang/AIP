package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

type ComposeOptions struct {
	InteractionProvider provider.Provider
	ExecutionProvider   provider.Provider
	Harness             outcome.Harness
	StateRoot           string
	CandidateRoot       string
	Clock               host.Clock
	IDs                 host.IDSource
}

func Compose(options ComposeOptions) (*host.TurnHost, error) {
	if options.InteractionProvider == nil || options.ExecutionProvider == nil || options.Harness == nil || options.Clock == nil || options.IDs == nil {
		return nil, fmt.Errorf("interaction provider, execution provider, Harness, Clock, and ID source are required")
	}
	stateRoot, err := absoluteRoot("state", options.StateRoot)
	if err != nil {
		return nil, err
	}
	candidateRoot, err := absoluteRoot("candidate", options.CandidateRoot)
	if err != nil {
		return nil, err
	}
	engine, err := execution.NewEngine(options.ExecutionProvider)
	if err != nil {
		return nil, err
	}
	diagnoser, err := diagnosis.NewProviderDiagnoser(options.ExecutionProvider)
	if err != nil {
		return nil, err
	}
	return host.New(host.Dependencies{
		Decider: interaction.NewProviderDecider(options.InteractionProvider), Engine: engine, Diagnoser: diagnoser, Harness: options.Harness,
		Store: state.NewStore(stateRoot), WorkGovernor: work.NewGovernor(),
		AuthorityGovernor: authority.NewGovernor(), OutcomeGovernor: outcome.NewGovernor(),
		CandidateRoot: candidateRoot, Clock: options.Clock, IDs: options.IDs,
	})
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
