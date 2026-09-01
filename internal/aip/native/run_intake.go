package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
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
	Request          control.AIPRunRequest
	OriginalRawInput string
	Assurance        userAssurancePreference
	Route            scope.RouteDecision
	Root             string
	Budget           *adapter.BudgetMeter
	Store            *aipruntime.SessionStore
	Graph            graph.GraphInstance
	Journal          *graph.FileRunJournal
	PreparationLimit int
	Resumed          bool
	ExecutionResume  *graph.RunSnapshot
}

const executionResumeArtifact = "execution-resume.json"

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
	if strings.TrimSpace(request.ResumeRunID) != "" {
		return s.resume(ctx, request)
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

	budget, err := newRunBudget(c)
	if err != nil {
		return runIntakeResult{}, err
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
	request.RawInput, request.Input = taskInput, taskInput
	if err := store.SetExperienceHome(c.experienceHome(store.Home)); err != nil {
		return runIntakeResult{}, err
	}
	if err := store.LinkParent(request.SessionPath); err != nil {
		return runIntakeResult{}, err
	}
	if request.BindRunID != nil {
		if err := request.BindRunID(store.Status.SessionID); err != nil {
			return runIntakeResult{}, fmt.Errorf("bind durable AIP Run identity: %w", err)
		}
	}
	compiler := s.Compiler
	compiled, journal, err := compiler.Start(ctx, request, route, root, store)
	if err != nil {
		return runIntakeResult{}, err
	}
	c.mu.Lock()
	c.status = contract.AIPRunStatus{
		Version: contract.Version, RunID: store.Status.SessionID, ParentSessionID: request.SessionPath,
		RunState: contract.RunStateRunning, DeliveryState: contract.DeliveryStateNone,
		VerificationState: contract.VerificationStateUnverified,
		Role:              "user", Risk: contract.ScopeLow, Budget: budget.Status(),
	}
	c.workbenchDir = store.Dir
	c.mu.Unlock()
	if err := c.transition(store, budget, contract.StateAligning, "aligning", "alignment.started", "", false); err != nil {
		return runIntakeResult{}, err
	}
	return runIntakeResult{
		Request: request, OriginalRawInput: original, Assurance: assurance, Route: route, Root: root,
		Budget: budget, Store: store, Graph: compiled, Journal: journal, PreparationLimit: 10,
	}, nil
}

func (s RunIntake) resume(ctx context.Context, request control.AIPRunRequest) (runIntakeResult, error) {
	c := s.Coordinator
	store, err := openRunStore(c, request)
	if err != nil {
		return runIntakeResult{}, fmt.Errorf("open paused AIP Run: %w", err)
	}
	if isClosedRunState(store.Status.State) {
		return runIntakeResult{}, fmt.Errorf("AIP Run %s is already closed", store.Status.SessionID)
	}
	if request.BindRunID != nil {
		if err := request.BindRunID(store.Status.SessionID); err != nil {
			return runIntakeResult{}, fmt.Errorf("bind resumed AIP Run identity: %w", err)
		}
	}
	root, err := filepath.Abs(strings.TrimSpace(store.Status.ProjectRoot))
	if err != nil || root == "" {
		return runIntakeResult{}, errors.New("paused AIP Run has no valid project workspace")
	}
	if requested := strings.TrimSpace(request.WorkspaceRoot); requested != "" {
		requested, err = filepath.Abs(boundedTaskRoot(requested, c.TaskRoot))
		if err != nil || !sameFilesystemPath(requested, root) {
			return runIntakeResult{}, errors.New("paused AIP Run belongs to a different project workspace")
		}
	}
	original := strings.TrimSpace(store.Status.Request)
	if original == "" {
		return runIntakeResult{}, errors.New("paused AIP Run has no durable request")
	}
	taskInput, assurance, err := splitUserAssurancePreference(original)
	if err != nil {
		return runIntakeResult{}, err
	}
	taskInput = semanticTaskInput(taskInput)
	route := scope.RouteDecision{Kind: scope.RouteExecute, Reason: "aip-run-resume"}

	budget, err := newRunBudget(c)
	if err != nil {
		return runIntakeResult{}, err
	}
	var manifest adapter.ModelCallManifest
	var manifestPointer *adapter.ModelCallManifest
	if err := readRunJSON(store.Dir, "model-calls.json", &manifest); err == nil {
		manifestPointer = &manifest
	} else if !os.IsNotExist(err) {
		return runIntakeResult{}, fmt.Errorf("restore AIP model call ledger: %w", err)
	}
	if err := budget.Restore(store.Status.Budget, manifestPointer); err != nil {
		return runIntakeResult{}, fmt.Errorf("restore AIP budget: %w", err)
	}

	journal := graph.NewFileRunJournal(filepath.Join(store.Dir, "run-journal"))
	commit, err := journal.Load(ctx)
	if err != nil {
		return runIntakeResult{}, fmt.Errorf("restore AIP graph journal: %w", err)
	}
	if commit.Snapshot.Terminal && !terminalGraphAwaitsAIPRunDecision(store.Status) {
		return runIntakeResult{}, fmt.Errorf("AIP Run %s has a terminal graph snapshot", store.Status.SessionID)
	}
	authority := contract.NormalizeAuthorityEnvelope(commit.Snapshot.Authority)
	if strings.TrimSpace(authority.ProjectRoot) == "" {
		if err := readRunJSON(store.Dir, "authority-envelope.json", &authority); err != nil && !os.IsNotExist(err) {
			return runIntakeResult{}, fmt.Errorf("restore AIP Authority: %w", err)
		}
		authority = contract.NormalizeAuthorityEnvelope(authority)
	}
	if strings.TrimSpace(authority.ProjectRoot) == "" {
		authority, err = authorityEnvelopeFromProfile(root, request.AuthorityProfile, request.Inputs)
		if err != nil {
			return runIntakeResult{}, err
		}
	}
	if !sameFilesystemPath(authority.ProjectRoot, root) {
		return runIntakeResult{}, errors.New("paused AIP Authority belongs to a different project workspace")
	}
	request.RawInput, request.Input, request.WorkspaceRoot = taskInput, taskInput, root
	request.Authority = authority
	var confirmed contract.IdeaBrief
	if err := readRunJSON(store.Dir, "idea-brief.json", &confirmed); err == nil {
		confirmed = contract.NormalizeBrief(confirmed)
		request.AdmissionBrief = &confirmed
	} else if !os.IsNotExist(err) {
		return runIntakeResult{}, fmt.Errorf("restore confirmed AIP meaning: %w", err)
	}

	graphInstance := commit.Snapshot.Graph
	var executionResume *graph.RunSnapshot
	if _, err := os.Stat(filepath.Join(store.Dir, executionResumeArtifact)); err == nil {
		snapshot := commit.Snapshot
		executionResume = &snapshot
	} else if !os.IsNotExist(err) {
		return runIntakeResult{}, err
	} else {
		if executionActivitiesStarted(commit.Snapshot.Graph) || len(commit.Snapshot.AttemptLedger.Reservations) > 0 || commit.Snapshot.CandidateCheckpoint != nil || len(commit.Snapshot.ActivityState) > 0 {
			return runIntakeResult{}, errors.New("paused execution has no durable execution manifest")
		}
		graphInstance, err = s.Compiler.Restart(ctx, request, route, root, store, journal, commit.Snapshot)
		if err != nil {
			return runIntakeResult{}, fmt.Errorf("restart blocked AIP preparation: %w", err)
		}
	}
	if err := store.ProjectState(contract.StateAligning, "run.resume.requested", "", "same AIP Run resumed from durable state"); err != nil {
		return runIntakeResult{}, err
	}
	if err := store.UpdateBudget(budget.Status()); err != nil {
		return runIntakeResult{}, err
	}
	c.mu.Lock()
	c.status = contract.AIPRunStatus{
		Version: contract.Version, RunID: store.Status.SessionID, ParentSessionID: store.Status.ParentSessionID,
		State: contract.StateAligning, RunState: contract.RunStateRunning,
		DeliveryState:     deliveryStateForCheckpoint(commit.Snapshot.CandidateCheckpoint),
		VerificationState: contract.VerificationStateUnverified,
		Stage:             "resuming", Role: "user", Risk: contract.ScopeLow, Budget: budget.Status(),
	}
	c.workbenchDir = store.Dir
	c.mu.Unlock()
	return runIntakeResult{
		Request: request, OriginalRawInput: original, Assurance: assurance, Route: route, Root: root,
		Budget: budget, Store: store, Graph: graphInstance, Journal: journal, PreparationLimit: 10,
		Resumed: true, ExecutionResume: executionResume,
	}, nil
}

func newRunBudget(c *Coordinator) (*adapter.BudgetMeter, error) {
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
		return nil, fmt.Errorf("freeze AIP model identity: %w", err)
	}
	if strings.TrimSpace(c.SyntheticProvider) != "" {
		budget.MarkSynthetic(c.SyntheticProvider)
	}
	return budget, nil
}

func openRunStore(c *Coordinator, request control.AIPRunRequest) (*aipruntime.SessionStore, error) {
	if strings.TrimSpace(request.SessionPath) != "" && strings.TrimSpace(c.StoreHome) == "" {
		return aipruntime.OpenLinkedSessionStore(request.SessionPath, request.ResumeRunID)
	}
	return aipruntime.OpenSessionStore(c.linkedRunHome(request.SessionPath), request.ResumeRunID)
}

func readRunJSON(dir, name string, target any) error {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func isClosedRunState(state contract.State) bool {
	switch state {
	case contract.StateReady, contract.StateAccepted, contract.StateRejected, contract.StateRolledBack:
		return true
	default:
		return false
	}
}

func terminalGraphAwaitsAIPRunDecision(status aipruntime.SessionStatus) bool {
	return status.State == contract.StateNeedsHumanReview &&
		strings.TrimSpace(status.CurrentNode) == "delivery"
}

func sameFilesystemPath(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(strings.TrimSpace(left))
	rightAbs, rightErr := filepath.Abs(strings.TrimSpace(right))
	if leftErr != nil || rightErr != nil {
		return false
	}
	return strings.EqualFold(filepath.Clean(leftAbs), filepath.Clean(rightAbs))
}

func deliveryStateForCheckpoint(checkpoint *graph.CandidateCheckpoint) contract.DeliveryState {
	if checkpoint != nil {
		return contract.DeliveryStateCandidate
	}
	return contract.DeliveryStateNone
}

type GraphCompiler struct{}

func (GraphCompiler) Start(ctx context.Context, request control.AIPRunRequest, route scope.RouteDecision, root string, store *aipruntime.SessionStore) (graph.GraphInstance, *graph.FileRunJournal, error) {
	journal := graph.NewFileRunJournal(filepath.Join(store.Dir, "run-journal"))
	instance, err := compileInitialGraph(request, route, root)
	if err != nil {
		return graph.GraphInstance{}, nil, err
	}
	if _, err := journal.Commit(ctx, graph.RunSnapshot{Graph: instance}, nil); err != nil {
		return graph.GraphInstance{}, nil, fmt.Errorf("persist initial graph snapshot: %w", err)
	}
	if err := writeInitialGraphArtifacts(store, instance); err != nil {
		return graph.GraphInstance{}, nil, err
	}
	return instance, journal, nil
}

func (GraphCompiler) Restart(ctx context.Context, request control.AIPRunRequest, route scope.RouteDecision, root string, store *aipruntime.SessionStore, journal *graph.FileRunJournal, previous graph.RunSnapshot) (graph.GraphInstance, error) {
	instance, err := compileInitialGraph(request, route, root)
	if err != nil {
		return graph.GraphInstance{}, err
	}
	if _, err := journal.Commit(ctx, graph.RunSnapshot{
		Graph: instance, Authority: previous.Authority, EvidenceIDs: previous.EvidenceIDs,
	}, nil); err != nil {
		return graph.GraphInstance{}, fmt.Errorf("persist resumed preparation graph: %w", err)
	}
	if err := writeInitialGraphArtifacts(store, instance); err != nil {
		return graph.GraphInstance{}, err
	}
	return instance, nil
}

func compileInitialGraph(request control.AIPRunRequest, route scope.RouteDecision, root string) (graph.GraphInstance, error) {
	_, _, template, err := buildGraphArtifacts(
		contract.IntentDraft{ID: "request-" + shortID(request.RawInput), Goal: request.RawInput, Requirements: []contract.IntentRequirement{{ID: "request", Description: request.RawInput}}},
		contract.AcceptanceBundle{Criteria: []contract.AcceptanceCriterion{{ID: "request", RequirementIDs: []string{"request"}, Description: request.RawInput}}},
		contract.ScopeProposal{}, false,
	)
	if err != nil {
		return graph.GraphInstance{}, err
	}
	instance, err := graph.Start(template, graph.GraphSeed{Request: request.RawInput, WorkspaceRoot: root, ParentSessionID: request.SessionPath, Route: string(route.Kind)})
	if err != nil {
		return graph.GraphInstance{}, err
	}
	return instance, nil
}

func writeInitialGraphArtifacts(store *aipruntime.SessionStore, instance graph.GraphInstance) error {
	for name, value := range map[string]any{
		"graph-instance.json": instance,
		"graph-state.json":    instance,
		"graph-template.json": instance.Template,
		"graph-seed.json":     instance,
	} {
		if _, err := store.WriteJSON(name, value); err != nil {
			return err
		}
	}
	return nil
}
