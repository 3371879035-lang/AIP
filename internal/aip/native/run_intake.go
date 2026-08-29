package native

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/control"
)

type runIntakeResult struct {
	Request              control.AIPRunRequest
	OriginalRawInput     string
	Assurance            userAssurancePreference
	Route                scope.RouteDecision
	ExploreClarification *exploreClarification
	Root                 string
	Budget               *adapter.BudgetMeter
	Store                *aipruntime.SessionStore
	Graph                graph.GraphInstance
	Journal              *graph.FileRunJournal
	PreparationLimit     int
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
	if strings.TrimSpace(request.SessionPath) != "" {
		parentSessionPath, err := filepath.Abs(request.SessionPath)
		if err != nil {
			return runIntakeResult{}, fmt.Errorf("resolve parent AIP session path: %w", err)
		}
		request.SessionPath = parentSessionPath
	}
	original := request.RawInput
	taskInput, assurance, err := splitUserAssurancePreference(original)
	if err != nil {
		return runIntakeResult{}, err
	}
	taskInput = semanticTaskInput(taskInput)
	route := scope.RouteDecision{Kind: scope.RouteExecute, Reason: "aip-task-admission"}
	if request.Mode == "" {
		// Standalone diagnostics that predate AIPTurnHost retain compatibility.
		// Product turns always carry a structural mode and never use phrase tables.
		route, err = routeForRequest(taskInput)
		if err != nil {
			return runIntakeResult{}, err
		}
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

	var store *aipruntime.SessionStore
	if strings.TrimSpace(request.SessionPath) != "" && strings.TrimSpace(c.StoreHome) == "" {
		store, err = aipruntime.NewLinkedSessionStore(request.SessionPath, original, root)
	} else {
		// Standalone diagnostics retain their explicitly configured artifact
		// home. The normal Reasonix production route leaves StoreHome empty and
		// therefore always uses the parent-session layout above.
		store, err = aipruntime.NewSessionStore(c.linkedRunHome(request.SessionPath), original, root)
	}
	if err != nil {
		return runIntakeResult{}, err
	}
	var clarification *exploreClarification
	if request.Mode == "" {
		taskInput, route, clarification = clarifyExploreIntent(ctx, request, taskInput, route)
	}
	request.RawInput, request.Input = taskInput, taskInput
	if clarification != nil {
		if _, err := store.WriteJSON("l1-explore-clarification.json", clarification); err != nil {
			return runIntakeResult{}, err
		}
		if err := store.Record("l1.explore.clarification", "l1-explore-clarification.json", clarification.Outcome); err != nil {
			return runIntakeResult{}, err
		}
	}
	if err := store.SetExperienceHome(c.experienceHome(store.Home)); err != nil {
		return runIntakeResult{}, err
	}
	if err := store.LinkParent(request.SessionPath); err != nil {
		return runIntakeResult{}, err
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
	c.workbenchDir = store.Dir
	c.mu.Unlock()
	if err := c.transition(store, budget, contract.StateAligning, "aligning", "alignment.started", "", false); err != nil {
		return runIntakeResult{}, err
	}
	return runIntakeResult{
		Request: request, OriginalRawInput: original, Assurance: assurance, Route: route, ExploreClarification: clarification, Root: root,
		Budget: budget, Store: store, Graph: compiled, Journal: journal, PreparationLimit: 10,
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
