package native

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/feedback"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/projectmemory"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/control"
)

type runIntakeResult struct {
	Request          control.AIPRunRequest
	OriginalInput    string
	Assurance        userAssurancePreference
	Route            scope.RouteDecision
	Root             string
	Budget           *adapter.BudgetMeter
	Store            *aipruntime.SessionStore
	FeedbackStore    feedback.Store
	Graph            graph.GraphInstance
	Journal          *graph.FileRunJournal
	PreparationLimit int
}

type RunIntake struct {
	Coordinator *Coordinator
	Compiler    GraphCompiler
}

func (s RunIntake) Start(ctx context.Context, request control.AIPRunRequest) (runIntakeResult, error) {
	c := s.Coordinator
	if c == nil {
		return runIntakeResult{}, errors.New("run intake requires a coordinator")
	}
	original := request.RawInput
	taskInput, assurance, err := splitUserAssurancePreference(original)
	if err != nil {
		return runIntakeResult{}, err
	}
	taskInput = stripHistoricalExperienceDirective(taskInput)
	route, err := routeForRequest(taskInput)
	if err != nil {
		return runIntakeResult{}, err
	}
	if route.Kind == scope.RouteChat {
		return runIntakeResult{}, errors.New("native AIP coordinator received a chat-only request")
	}
	root := strings.TrimSpace(request.WorkspaceRoot)
	if root == "" {
		root = strings.TrimSpace(c.ProjectRoot)
	}
	root = boundedTaskRoot(root, c.TaskRoot)
	root, err = filepath.Abs(root)
	if err != nil || root == "" {
		return runIntakeResult{}, errors.New("AIP requires a valid project workspace")
	}

	budget := adapter.NewNativeBudgetMeter(c.budgetLimit(), c.modelCallLimit())
	provider, model := c.Provider, c.Model
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		if strings.TrimSpace(provider) == "" {
			provider = c.SyntheticProvider
		}
		if strings.TrimSpace(model) == "" {
			model = "synthetic"
		}
	}
	if err := budget.SetModelIdentity(provider, model, c.Endpoint); err != nil {
		return runIntakeResult{}, fmt.Errorf("freeze AIP model identity: %w", err)
	}
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		budget.MarkSynthetic(c.SyntheticProvider)
	}

	store, err := aipruntime.NewSessionStore(c.linkedRunHome(request.SessionPath), original, root)
	if err != nil {
		return runIntakeResult{}, err
	}
	request.RawInput, request.Input = taskInput, taskInput
	if err := store.SetExperienceHome(c.experienceHome(store.Home)); err != nil {
		return runIntakeResult{}, err
	}
	if err := store.LinkParent(request.SessionPath); err != nil {
		return runIntakeResult{}, err
	}
	memoryHome, projectRoot := store.ProjectMemoryScope()
	feedbackStore, _, err := projectmemory.FeedbackStore(memoryHome, projectRoot)
	if err != nil {
		return runIntakeResult{}, c.stop(store, budget, contract.StateNeedsHumanReview, "feedback-store", err.Error(), false)
	}

	compiler := s.Compiler
	compiled, journal, err := compiler.Start(ctx, request, route, root, store)
	if err != nil {
		return runIntakeResult{}, err
	}
	c.mu.Lock()
	c.status = contract.AIPRunStatus{
		Version: contract.Version, RunID: store.Status.SessionID, ParentSessionID: request.SessionPath,
		Role: "user", Risk: contract.ScopeLow, Budget: budget.Status(),
	}
	c.mu.Unlock()
	if err := c.transition(store, budget, contract.StateAligning, "aligning", "alignment.started", "", false); err != nil {
		return runIntakeResult{}, err
	}
	return runIntakeResult{
		Request: request, OriginalInput: original, Assurance: assurance, Route: route, Root: root,
		Budget: budget, Store: store, FeedbackStore: feedbackStore, Graph: compiled, Journal: journal, PreparationLimit: 10,
	}, nil
}

type GraphCompiler struct{}

func (GraphCompiler) Start(ctx context.Context, request control.AIPRunRequest, route scope.RouteDecision, root string, store *aipruntime.SessionStore) (graph.GraphInstance, *graph.FileRunJournal, error) {
	_, template, err := buildGraphArtifacts(
		contract.IntentDraft{ID: "request-" + shortID(request.RawInput), Goal: request.RawInput, Requirements: []contract.IntentRequirement{{ID: "request", Description: request.RawInput}}},
		contract.AcceptanceBundle{Criteria: []contract.AcceptanceCriterion{{ID: "request", RequirementIDs: []string{"request"}, Description: request.RawInput}}},
		contract.ScopeProposal{}, false,
	)
	if err != nil {
		return graph.GraphInstance{}, nil, err
	}
	instance, err := graph.Start(template, graph.GraphSeed{Request: request.RawInput, WorkspaceRoot: root, ParentSessionID: request.SessionPath, Route: string(route.Kind)})
	if err != nil {
		return graph.GraphInstance{}, nil, err
	}
	journal := graph.NewFileRunJournal(filepath.Join(store.Dir, "run-journal"))
	if _, err := journal.Commit(ctx, graph.RunSnapshot{Graph: instance}, nil); err != nil {
		return graph.GraphInstance{}, nil, fmt.Errorf("persist initial graph snapshot: %w", err)
	}
	for name, value := range map[string]any{
		"graph-instance.json": instance,
		"graph-state.json":    instance,
		"graph-template.json": template,
		"graph-seed.json":     instance,
	} {
		if _, err := store.WriteJSON(name, value); err != nil {
			return graph.GraphInstance{}, nil, err
		}
	}
	return instance, journal, nil
}
