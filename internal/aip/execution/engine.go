// Package execution composes AIP's authorized execution capabilities and
// reports facts. It cannot decide Run, Verification, Acceptance, Delivery, or
// user-facing meaning.
package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/artifact"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/nilutil"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

// Engine is the AIP-owned composition of low-level execution capabilities.
// Its provider, Session, Agent Loop, registry, and tools are implementations,
// not product-policy owners.
type Engine struct {
	model provider.Provider
}

func NewEngine(model provider.Provider) (*Engine, error) {
	if nilutil.IsNil(model) {
		return nil, fmt.Errorf("AIP Execution Engine provider is required")
	}
	return &Engine{model: model}, nil
}

func (e *Engine) Execute(ctx context.Context, request Request) (Result, error) {
	if e == nil || nilutil.IsNil(e.model) {
		return Result{}, fmt.Errorf("AIP Execution Engine provider is required")
	}
	if err := ValidateRequest(request); err != nil {
		return Result{}, err
	}

	registry := tool.NewRegistry()
	processSandbox := sandbox.Spec{
		Mode:       "enforce",
		WriteRoots: request.Authority.WriteRoots(),
		Network:    request.Authority.Allows(authority.SendToNetwork),
	}
	processFacts := processBoundaryFacts{
		enforcement: "sandbox",
		writeRoots:  request.Authority.WriteRoots(),
		network:     "blocked",
	}
	if processSandbox.Network {
		processFacts.network = "allowed"
	}
	if !sandbox.Available() {
		processSandbox.Mode = "off"
		processFacts.enforcement = "host"
		processFacts.writeRoots = nil
		processFacts.network = "uncontrolled"
	}
	sink := newEventFacts(request.Workspace, processFacts)
	workspace := builtin.Workspace{
		Dir:        request.Workspace,
		WriteRoots: request.Authority.WriteRoots(),
		Bash:       processSandbox,
	}
	for _, candidate := range workspace.Tools("read_file", "write_file", "edit_file", "bash") {
		if candidate.Name() == "bash" {
			observed, observeErr := observeProcessExecution(candidate, sink.recordProcessBoundary)
			if observeErr != nil {
				return Result{}, observeErr
			}
			candidate = observed
		}
		registry.Add(candidate)
	}
	if inputs := request.Contract.Inputs(); len(inputs) != 0 {
		inspector, err := artifact.NewInspector(inputs)
		if err != nil {
			return Result{}, fmt.Errorf("compose artifact inspection: %w", err)
		}
		registry.Add(inspector)
	}

	gate, err := authority.NewGate(request.Authority, registry, request.Workspace, sink.recordDenial)
	if err != nil {
		return Result{}, err
	}
	session := agent.NewSession(executionPrompt(request))
	session.Add(provider.Message{Role: provider.RoleUser, Content: "Carry out the authorized task in the candidate workspace and report the work performed."})
	_, err = agent.RunProtocol(ctx, agent.ProtocolRequest{
		Provider: e.model, Messages: session.Snapshot(), Tools: registry, Gate: gate, Sink: sink, MaxSteps: 32,
	})
	if err != nil {
		sink.recordExecutionError(err)
	}
	return sink.result(request.Workspace), nil
}

func executionPrompt(request Request) string {
	draft, err := json.Marshal(request.Contract.Draft())
	if err != nil {
		draft = []byte(`{"goal":"unavailable"}`)
	}
	parts := []string{
		"You execute an authorized task inside AIP.",
		"AIP owns task meaning, Authority, Run state, verification, acceptance, delivery, and user-facing status.",
		"Choose implementation details, use only supplied capabilities, and report actions and observed results.",
		"Do not reinterpret the Task Contract, expand Authority, or assign product outcome states.",
		"Task Contract: " + string(draft),
		"Candidate workspace: " + request.Workspace,
	}
	disclosed := make([]work.InputArtifact, 0)
	for _, input := range request.Contract.Inputs() {
		if request.Authority.AllowsDisclosurePath(input.Path) {
			disclosed = append(disclosed, input)
		}
	}
	if len(disclosed) != 0 {
		encoded, err := json.Marshal(disclosed)
		if err == nil {
			parts = append(parts, "Task inputs available through authorized file tools: "+string(encoded))
		}
	}
	return strings.Join(parts, "\n")
}
