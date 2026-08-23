package native

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

const runNodeExecutorSnapshotVersion = "aip.graph-executor/v1"

type runNodeExecutorSnapshot struct {
	Version                   string                              `json:"version"`
	Activity                  *aipruntime.ActivityRunnerSnapshot  `json:"activity,omitempty"`
	PrecheckRuns              int                                 `json:"precheck_runs"`
	RequireManualDelivery     bool                                `json:"require_manual_delivery"`
	OutcomeReviewRequired     bool                                `json:"outcome_review_required"`
	DecisionContext           string                              `json:"decision_context,omitempty"`
	MethodBaseContext         string                              `json:"method_base_context,omitempty"`
	PublishedFeedback         *aipruntime.FailureEvidence         `json:"published_feedback,omitempty"`
	RepairSessionReady        bool                                `json:"repair_session_ready"`
	Publication               graph.L3OutcomePublication          `json:"publication"`
	Critic                    graph.L2CriticRecord                `json:"critic"`
	Arbitration               graph.L1ArbitrationRecord           `json:"arbitration"`
	Replan                    graph.L2ReplanRecord                `json:"replan"`
	Delivery                  graph.L1DeliveryReport              `json:"delivery"`
	RecoveryResearch          adapter.OutcomeResearchResult       `json:"recovery_research"`
	RecoveryResearchCompleted bool                                `json:"recovery_research_completed"`
	Inspection                graph.OutcomeInspectionReceipt      `json:"inspection"`
	InspectionCounts          map[int]int                         `json:"inspection_counts,omitempty"`
	InspectionInputs          []string                            `json:"inspection_inputs,omitempty"`
	PreviousFingerprint       string                              `json:"previous_fingerprint,omitempty"`
	RepeatedFailures          int                                 `json:"repeated_failures"`
	LastBuilderSession        string                              `json:"last_builder_session,omitempty"`
	CriticSession             string                              `json:"critic_session,omitempty"`
	ArbitrationSession        string                              `json:"arbitration_session,omitempty"`
	ReplanSession             string                              `json:"replan_session,omitempty"`
	DeliverySession           string                              `json:"delivery_session,omitempty"`
	MethodWorkResults         map[string]adapter.MethodWorkResult `json:"method_work_results,omitempty"`
}

type activitySnapshotter interface {
	Snapshot() aipruntime.ActivityRunnerSnapshot
}

func (e *runNodeExecutor) marshalActivityState() (json.RawMessage, error) {
	state := runNodeExecutorSnapshot{
		Version:      runNodeExecutorSnapshotVersion,
		PrecheckRuns: e.precheckRuns, RequireManualDelivery: e.requireManualDelivery,
		OutcomeReviewRequired: e.outcomeReviewRequired, DecisionContext: e.decisionContext, MethodBaseContext: e.methodBaseContext,
		PublishedFeedback: e.publishedFeedback, RepairSessionReady: e.repairSessionReady,
		Publication: e.publication, Critic: e.critic, Arbitration: e.arbitration,
		Replan: e.replan, Delivery: e.delivery, RecoveryResearch: e.recoveryResearch,
		RecoveryResearchCompleted: e.recoveryResearchCompleted, Inspection: e.inspection,
		InspectionCounts: cloneIntMap(e.inspectionCounts), InspectionInputs: sortedSetKeys(e.inspectionInputs),
		PreviousFingerprint: e.previousFingerprint, RepeatedFailures: e.repeatedFailures,
		LastBuilderSession: e.lastBuilderSession, CriticSession: e.criticSession,
		ArbitrationSession: e.arbitrationSession, ReplanSession: e.replanSession,
		DeliverySession: e.deliverySession, MethodWorkResults: cloneMethodWorkResults(e.methodWorkResults),
	}
	if session, ok := e.session.(activitySnapshotter); ok {
		activity := session.Snapshot()
		state.Activity = &activity
	}
	data, err := json.Marshal(state)
	if err != nil {
		return nil, fmt.Errorf("marshal graph executor activity state: %w", err)
	}
	return data, nil
}

// RestoreRunSnapshot rehydrates the Host-owned activity handoffs after
// GraphRunner has validated and recovered the journal hash chain.
func (e *runNodeExecutor) RestoreRunSnapshot(snapshot graph.RunSnapshot) error {
	if e == nil {
		return errors.New("graph executor is required")
	}
	if err := validateAttemptLedgerSnapshot(snapshot.AttemptLedger); err != nil {
		return err
	}
	checkpoint, patch, err := loadCandidateCheckpoint(e.request.ArtifactsDir, snapshot.CandidateCheckpoint, snapshot.AttemptLedger)
	if err != nil {
		return err
	}
	var state runNodeExecutorSnapshot
	if len(snapshot.ActivityState) > 0 {
		if err := json.Unmarshal(snapshot.ActivityState, &state); err != nil {
			return fmt.Errorf("decode graph executor activity state: %w", err)
		}
		if state.Version != runNodeExecutorSnapshotVersion {
			return errors.New("unsupported graph executor activity state version")
		}
	} else if executionActivitiesStarted(snapshot.Graph) {
		return errors.New("committed graph is missing resumable activity state")
	}

	if e.session != nil {
		e.session.Close()
	}
	e.request.AttemptLedger = graph.NewBuilderAttemptLedgerFromSnapshot(snapshot.AttemptLedger)
	e.request.CandidateStore = graph.NewCandidateCheckpointStoreFromSnapshot(checkpoint)
	e.failureRecords = append([]graph.FailureRecord(nil), snapshot.Failures...)

	if state.Activity != nil {
		runner, restoreErr := aipruntime.RestoreActivityRunner(e.request, *state.Activity, patch)
		if restoreErr != nil {
			return fmt.Errorf("restore runtime activities: %w", restoreErr)
		}
		e.session = runner
	} else {
		e.session = aipruntime.NewActivityRunner(e.request)
	}
	e.restoreExecutorState(state)
	e.result = e.session.Result()
	e.handlers = e.runtimeHandlers()
	return nil
}

func (e *runNodeExecutor) restoreExecutorState(state runNodeExecutorSnapshot) {
	e.precheckRuns = state.PrecheckRuns
	e.requireManualDelivery = state.RequireManualDelivery
	e.outcomeReviewRequired = state.OutcomeReviewRequired
	e.decisionContext = state.DecisionContext
	e.methodBaseContext = state.MethodBaseContext
	if e.methodBaseContext == "" {
		e.methodBaseContext = state.DecisionContext
	}
	e.publishedFeedback = state.PublishedFeedback
	e.repairSessionReady = state.RepairSessionReady
	e.publication, e.critic, e.arbitration = state.Publication, state.Critic, state.Arbitration
	e.replan, e.delivery = state.Replan, state.Delivery
	e.recoveryResearch, e.recoveryResearchCompleted = state.RecoveryResearch, state.RecoveryResearchCompleted
	e.inspection = state.Inspection
	e.inspectionCounts = cloneIntMap(state.InspectionCounts)
	e.inspectionInputs = make(map[string]struct{}, len(state.InspectionInputs))
	for _, value := range state.InspectionInputs {
		e.inspectionInputs[value] = struct{}{}
	}
	e.previousFingerprint, e.repeatedFailures = state.PreviousFingerprint, state.RepeatedFailures
	e.lastBuilderSession, e.criticSession = state.LastBuilderSession, state.CriticSession
	e.arbitrationSession, e.replanSession = state.ArbitrationSession, state.ReplanSession
	e.deliverySession = state.DeliverySession
	e.methodWorkResults = cloneMethodWorkResults(state.MethodWorkResults)
	e.reservedAttempt = nil
	e.request.DecisionContextProvider = func() string { return e.decisionContext }
	e.request.FeedbackProvider = func(_ *aipruntime.FailureEvidence) *aipruntime.FailureEvidence { return e.publishedFeedback }
	e.request.AttemptReservationProvider = e.consumeBuilderAttempt
	if e.session != nil {
		e.session.SetDecisionContext(e.decisionContext)
	}
}

func validateAttemptLedgerSnapshot(snapshot graph.BuilderAttemptLedgerSnapshot) error {
	if snapshot.Version != graph.ExecutionStateVersion {
		return errors.New("unsupported Builder attempt ledger version")
	}
	if snapshot.Limit <= 0 || len(snapshot.Reservations) > snapshot.Limit {
		return errors.New("invalid Builder attempt ledger bounds")
	}
	for index, reservation := range snapshot.Reservations {
		if reservation.Attempt != index+1 || strings.TrimSpace(reservation.Reason) == "" {
			return errors.New("invalid Builder attempt ledger sequence")
		}
	}
	return nil
}

func loadCandidateCheckpoint(artifactsDir string, value *graph.CandidateCheckpoint, ledger graph.BuilderAttemptLedgerSnapshot) (*graph.CandidateCheckpoint, []byte, error) {
	if value == nil {
		return nil, nil, nil
	}
	checkpoint := value.Normalize()
	if checkpoint.Version != graph.ExecutionStateVersion || checkpoint.Attempt <= 0 || checkpoint.Attempt > len(ledger.Reservations) {
		return nil, nil, errors.New("candidate checkpoint does not match the Builder attempt ledger")
	}
	if strings.TrimSpace(checkpoint.PatchArtifact) == "" || strings.TrimSpace(checkpoint.CumulativePatchSHA256) == "" {
		return nil, nil, errors.New("candidate checkpoint is missing its patch artifact or hash")
	}
	path, err := resolveRunArtifact(artifactsDir, checkpoint.PatchArtifact)
	if err != nil {
		return nil, nil, err
	}
	patch, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read candidate checkpoint patch: %w", err)
	}
	sum := sha256.Sum256(patch)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, checkpoint.CumulativePatchSHA256) {
		return nil, nil, errors.New("candidate checkpoint patch hash mismatch")
	}
	checkpoint.CumulativePatchSHA256 = actual
	checkpoint.CumulativePatch = append([]byte(nil), patch...)
	return &checkpoint, patch, nil
}

func resolveRunArtifact(root, name string) (string, error) {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(name) == "" || filepath.IsAbs(name) {
		return "", errors.New("candidate checkpoint artifact path is invalid")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	targetAbs, err := filepath.Abs(filepath.Join(rootAbs, filepath.Clean(name)))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(rootAbs, targetAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("candidate checkpoint artifact escapes the run directory")
	}
	return targetAbs, nil
}

func executionActivitiesStarted(instance graph.GraphInstance) bool {
	for _, id := range []string{"precheck", "builder", "harness", "checker", "deliver"} {
		if state, ok := instance.State[id]; ok && state.Status != graph.Pending {
			return true
		}
	}
	return false
}

func cloneIntMap(value map[int]int) map[int]int {
	if value == nil {
		return nil
	}
	clone := make(map[int]int, len(value))
	for key, item := range value {
		clone[key] = item
	}
	return clone
}

func sortedSetKeys(value map[string]struct{}) []string {
	result := make([]string, 0, len(value))
	for key := range value {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func cloneMethodWorkResults(value map[string]adapter.MethodWorkResult) map[string]adapter.MethodWorkResult {
	if value == nil {
		return nil
	}
	clone := make(map[string]adapter.MethodWorkResult, len(value))
	for key, item := range value {
		clone[key] = item
	}
	return clone
}
