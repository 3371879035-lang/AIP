// Package host sequences AIP-owned modules for one top-level turn. It owns no
// duplicate lifecycle, authority, verification, or delivery state.
package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/presentation"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

type Decider interface {
	Decide(context.Context, string) (interaction.Result, error)
}

type Clock interface {
	Now() time.Time
}

type IDSource interface {
	Next(kind string) (string, error)
}

type Dependencies struct {
	Decider           Decider
	Engine            *execution.Engine
	Harness           outcome.Harness
	Store             *state.Store
	WorkGovernor      *work.Governor
	AuthorityGovernor *authority.Governor
	OutcomeGovernor   *outcome.Governor
	CandidateRoot     string
	Clock             Clock
	IDs               IDSource
}

type TurnHost struct {
	dependencies Dependencies
}

type TurnRequest struct {
	UserInput string
	Workspace string
}

// Receipt is a read-only snapshot of the typed records formed by this turn.
// It is not a second persistence model.
type Receipt struct {
	Disposition  interaction.Disposition
	Message      string
	RunID        string
	AttemptID    string
	EvidenceIDs  []string
	AcceptanceID string
	DeliveryID   string
	RunStatus    work.RunStatus
	Verification outcome.VerificationStrength
	Delivery     outcome.DeliveryStatus
	View         *presentation.View
}

func New(dependencies Dependencies) (*TurnHost, error) {
	if dependencies.Decider == nil || dependencies.Engine == nil || dependencies.Harness == nil ||
		dependencies.Store == nil || dependencies.WorkGovernor == nil || dependencies.AuthorityGovernor == nil ||
		dependencies.OutcomeGovernor == nil || dependencies.Clock == nil || dependencies.IDs == nil {
		return nil, fmt.Errorf("all AIP TurnHost dependencies are required")
	}
	root, err := filepath.Abs(strings.TrimSpace(dependencies.CandidateRoot))
	if err != nil || root == "" || filepath.Clean(root) != root {
		return nil, fmt.Errorf("candidate root must be an absolute clean path")
	}
	dependencies.CandidateRoot = root
	return &TurnHost{dependencies: dependencies}, nil
}

func (h *TurnHost) HandleTurn(ctx context.Context, request TurnRequest) (Receipt, error) {
	if h == nil {
		return Receipt{}, fmt.Errorf("AIP TurnHost is required")
	}
	result, err := h.dependencies.Decider.Decide(ctx, request.UserInput)
	if err != nil {
		if errors.Is(err, interaction.ErrInteractionFormat) {
			return Receipt{Message: "AIP could not form a valid turn. No work was started."}, err
		}
		return Receipt{}, err
	}
	if err := interaction.Validate(result); err != nil {
		return Receipt{}, err
	}
	switch result.Disposition {
	case interaction.Chat:
		return Receipt{Disposition: interaction.Chat, Message: result.Message}, nil
	case interaction.Run:
		return h.handleRun(ctx, request, result)
	default:
		return Receipt{}, fmt.Errorf("disposition %q is not part of the first persistent-work slice", result.Disposition)
	}
}

func (h *TurnHost) handleRun(ctx context.Context, request TurnRequest, interactionResult interaction.Result) (Receipt, error) {
	workspace, err := filepath.Abs(strings.TrimSpace(request.Workspace))
	if err != nil || workspace == "" {
		return Receipt{}, fmt.Errorf("resolve source workspace: %w", err)
	}
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return Receipt{}, fmt.Errorf("source workspace must be a directory: %w", err)
	}
	runID, err := h.nextID("run")
	if err != nil {
		return Receipt{}, err
	}
	authorityID, err := h.nextID("authority")
	if err != nil {
		return Receipt{}, err
	}
	createdAt := h.dependencies.Clock.Now()
	contract, err := h.dependencies.WorkGovernor.NewTaskContractRevision(runID, 1, *interactionResult.Contract, createdAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Task Contract: %w", err)
	}
	runRoot := filepath.Join(h.dependencies.CandidateRoot, runID)
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return Receipt{}, fmt.Errorf("create Run candidate root: %w", err)
	}
	run, err := h.dependencies.WorkGovernor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: authorityID,
		CandidateWorkspaceRoot: runRoot, CreatedAt: createdAt,
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("create Run: %w", err)
	}
	attempt, err := h.dependencies.WorkGovernor.NewAttempt(run, 1, createdAt)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Attempt: %w", err)
	}
	grant, err := h.dependencies.AuthorityGovernor.NewFirstSliceGrant(authorityID, run, workspace)
	if err != nil {
		return Receipt{}, fmt.Errorf("create Authority Grant: %w", err)
	}
	if err := h.dependencies.Store.SaveInitialWork(ctx, contract, run, attempt, grant); err != nil {
		return Receipt{}, fmt.Errorf("persist initial work: %w", err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, workspace)
	if err != nil {
		return Receipt{}, fmt.Errorf("create candidate: %w", err)
	}
	executionRequest := execution.Request{
		RunID: run.ID(), AttemptID: attempt.ID(), Workspace: candidate.WorkspacePath(),
		Contract: contract, Authority: grant,
	}
	executionResult, err := h.dependencies.Engine.Execute(ctx, executionRequest)
	if err != nil {
		return Receipt{}, fmt.Errorf("execute candidate: %w", err)
	}
	if err := execution.ValidateResult(executionRequest, executionResult); err != nil {
		return Receipt{}, fmt.Errorf("validate execution facts: %w", err)
	}
	if executionResult.CandidateRoot != candidate.WorkspacePath() {
		return Receipt{}, fmt.Errorf("Execution Engine did not return the current candidate")
	}
	finishedAttempt, err := h.dependencies.WorkGovernor.SucceedAttempt(run, attempt, candidate, h.dependencies.Clock.Now())
	if err != nil {
		return Receipt{}, fmt.Errorf("seal Attempt candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveAttempt(ctx, run, attempt, finishedAttempt); err != nil {
		return Receipt{}, fmt.Errorf("persist Attempt result: %w", err)
	}

	evidence := make([]outcome.EvidenceRecord, 0, len(executionResult.Facts)+4)
	for _, fact := range executionResult.Facts {
		record, recordErr := h.recordExecutionEvidence(ctx, contract, run, finishedAttempt, fact)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	findings, err := h.dependencies.Harness.Verify(ctx, outcome.VerifyRequest{
		RunID: run.ID(), AttemptID: finishedAttempt.ID(), CandidateRoot: candidate.WorkspacePath(), Contract: contract,
	})
	if err != nil {
		return Receipt{}, fmt.Errorf("verify candidate: %w", err)
	}
	for _, finding := range findings {
		record, recordErr := h.recordHarnessEvidence(ctx, contract, run, finishedAttempt, finding)
		if recordErr != nil {
			return Receipt{}, recordErr
		}
		evidence = append(evidence, record)
	}
	acceptanceID, err := h.nextID("acceptance")
	if err != nil {
		return Receipt{}, err
	}
	acceptance, err := h.dependencies.OutcomeGovernor.Evaluate(acceptanceID, contract, run, finishedAttempt, evidence)
	if err != nil {
		return Receipt{}, fmt.Errorf("evaluate Acceptance: %w", err)
	}
	if err := h.dependencies.Store.SaveAcceptance(ctx, contract, run, finishedAttempt, acceptance, evidence); err != nil {
		return Receipt{}, fmt.Errorf("persist Acceptance: %w", err)
	}

	var finalRun work.RunRecord
	if acceptance.Strength() == outcome.Verified {
		finalRun, err = h.dependencies.WorkGovernor.CompleteRun(run, acceptance.ID(), h.dependencies.Clock.Now())
	} else {
		finalRun, err = h.dependencies.WorkGovernor.BlockRun(run, "required verification did not pass", h.dependencies.Clock.Now())
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("transition Run: %w", err)
	}
	if err := h.dependencies.Store.SaveRun(ctx, run, finalRun); err != nil {
		return Receipt{}, fmt.Errorf("persist Run transition: %w", err)
	}
	deliveryID, err := h.nextID("delivery")
	if err != nil {
		return Receipt{}, err
	}
	limits := acceptance.UnmetConditions()
	if acceptance.Strength() != outcome.Verified && len(limits) == 0 {
		limits = []string{"required verification evidence is not available"}
	}
	delivery, err := h.dependencies.OutcomeGovernor.OfferCandidate(deliveryID, finalRun, finishedAttempt, candidate, acceptance, limits)
	if err != nil {
		return Receipt{}, fmt.Errorf("offer candidate: %w", err)
	}
	if err := h.dependencies.Store.SaveDeliveryCandidate(ctx, finalRun, finishedAttempt, acceptance, delivery); err != nil {
		return Receipt{}, fmt.Errorf("persist candidate Delivery: %w", err)
	}
	view, err := presentation.Project(finalRun, acceptance.Strength(), &delivery, evidenceIDs(evidence))
	if err != nil {
		return Receipt{}, fmt.Errorf("project user view: %w", err)
	}

	draft := contract.Draft()
	interactionResult.Contract = &draft
	return Receipt{
		Disposition: interactionResult.Disposition, Message: view.Summary,
		RunID: run.ID(), AttemptID: finishedAttempt.ID(), EvidenceIDs: evidenceIDs(evidence),
		AcceptanceID: acceptance.ID(), DeliveryID: delivery.ID(), RunStatus: finalRun.Status(),
		Verification: acceptance.Strength(), Delivery: delivery.Status(), View: &view,
	}, nil
}

func (h *TurnHost) recordExecutionEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, fact execution.Fact) (outcome.EvidenceRecord, error) {
	id, err := h.nextID("evidence")
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordExecutionFact(id, contract, run, attempt, fact)
	if err == nil {
		err = h.dependencies.Store.SaveEvidence(ctx, contract, run, attempt, record)
	}
	return record, err
}

func (h *TurnHost) recordHarnessEvidence(ctx context.Context, contract work.TaskContractRevision, run work.RunRecord, attempt work.AttemptRecord, finding outcome.Finding) (outcome.EvidenceRecord, error) {
	id, err := h.nextID("evidence")
	if err != nil {
		return outcome.EvidenceRecord{}, err
	}
	record, err := h.dependencies.OutcomeGovernor.RecordHarnessFinding(id, contract, run, attempt, finding)
	if err == nil {
		err = h.dependencies.Store.SaveEvidence(ctx, contract, run, attempt, record)
	}
	return record, err
}

func (h *TurnHost) nextID(kind string) (string, error) {
	id, err := h.dependencies.IDs.Next(kind)
	if err != nil {
		return "", fmt.Errorf("allocate %s id: %w", kind, err)
	}
	if strings.TrimSpace(id) == "" {
		return "", fmt.Errorf("allocate %s id: empty id", kind)
	}
	return id, nil
}

func evidenceIDs(records []outcome.EvidenceRecord) []string {
	ids := make([]string, len(records))
	for index, record := range records {
		ids[index] = record.ID()
	}
	return ids
}
