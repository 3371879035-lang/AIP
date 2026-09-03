// Package reasonix adapts the mature Reasonix agent loop and file tools to the
// narrow AIP execution Runtime port. It reports execution facts only.
package reasonix

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/agent"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

type Runtime struct {
	provider provider.Provider
}

func New(provider provider.Provider) *Runtime {
	return &Runtime{provider: provider}
}

func (r *Runtime) Execute(ctx context.Context, request execution.Request) (execution.Result, error) {
	if r == nil || r.provider == nil {
		return execution.Result{}, fmt.Errorf("Reasonix execution provider is required")
	}
	if err := execution.ValidateRequest(request); err != nil {
		return execution.Result{}, err
	}

	registry := tool.NewRegistry()
	workspace := builtin.Workspace{Dir: request.Workspace, WriteRoots: request.Authority.WriteRoots()}
	for _, candidate := range workspace.Tools("read_file", "write_file", "edit_file") {
		registry.Add(candidate)
	}

	sink := newFactSink(request.Workspace)
	gate, err := authority.NewGate(request.Authority, registry, request.Workspace, sink.recordDenial)
	if err != nil {
		return execution.Result{}, err
	}
	session := agent.NewSession(systemPrompt(request))
	runner := agent.New(r.provider, registry, session, agent.Options{Gate: gate}, sink)
	if err := runner.Run(ctx, "Carry out the task contract in the provided candidate workspace and report the work performed."); err != nil {
		return execution.Result{}, err
	}
	return sink.result(request.Workspace), nil
}

func systemPrompt(request execution.Request) string {
	draft, err := json.Marshal(request.Contract.Draft())
	if err != nil {
		draft = []byte(`{"goal":"unavailable"}`)
	}
	return strings.Join([]string{
		"You are a replaceable execution Worker inside AIP.",
		"AIP owns task meaning, authority, Run state, verification, acceptance, delivery, and user-facing status.",
		"You may choose implementation details, use only the tools supplied to you, and report execution facts or proposed actions.",
		"Do not reinterpret the task contract, expand authority, or assign product outcome states.",
		"Task contract: " + string(draft),
		"Candidate workspace: " + request.Workspace,
	}, "\n")
}

var _ execution.Runtime = (*Runtime)(nil)
