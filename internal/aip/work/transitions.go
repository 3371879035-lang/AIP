package work

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (g *Governor) FailAttempt(run RunRecord, attempt AttemptRecord, reason string, finishedAt time.Time) (AttemptRecord, error) {
	if !g.owns(run.owner) || !g.owns(attempt.owner) || run.status != RunRunning || attempt.status != AttemptRunning {
		return AttemptRecord{}, fmt.Errorf("only the owning Governor can fail a running attempt")
	}
	if err := ValidateCurrentAttempt(run, attempt); err != nil {
		return AttemptRecord{}, err
	}
	if strings.TrimSpace(reason) == "" || finishedAt.Before(run.updatedAt) {
		return AttemptRecord{}, fmt.Errorf("attempt failure requires a reason and monotonic finish time")
	}
	predecessorTag := attempt.authenticationTag()
	attempt.failure = strings.TrimSpace(reason)
	attempt.finishedAt = &finishedAt
	attempt.status = AttemptFailed
	attempt.predecessorTag = predecessorTag
	attempt.version++
	return attempt, validateAttempt(attempt)
}

func (g *Governor) InterruptAttempt(run RunRecord, attempt AttemptRecord, reason string, finishedAt time.Time) (AttemptRecord, error) {
	if !g.owns(run.owner) || !g.owns(attempt.owner) || run.status != RunRunning || attempt.status != AttemptRunning {
		return AttemptRecord{}, fmt.Errorf("only the owning Governor can interrupt a running attempt")
	}
	if err := ValidateCurrentAttempt(run, attempt); err != nil {
		return AttemptRecord{}, err
	}
	if strings.TrimSpace(reason) == "" || finishedAt.Before(run.updatedAt) {
		return AttemptRecord{}, fmt.Errorf("attempt interruption requires a reason and monotonic finish time")
	}
	predecessorTag := attempt.authenticationTag()
	attempt.interruption = strings.TrimSpace(reason)
	attempt.finishedAt = &finishedAt
	attempt.status = AttemptInterrupted
	attempt.predecessorTag = predecessorTag
	attempt.version++
	return attempt, validateAttempt(attempt)
}

func (g *Governor) SucceedAttempt(run RunRecord, attempt AttemptRecord, candidate Candidate, finishedAt time.Time) (AttemptRecord, error) {
	if !g.owns(run.owner) || !g.owns(attempt.owner) || run.status != RunRunning || attempt.status != AttemptRunning {
		return AttemptRecord{}, fmt.Errorf("only the owning Governor can finish a running attempt")
	}
	if err := ValidateCurrentAttempt(run, attempt); err != nil {
		return AttemptRecord{}, err
	}
	candidateHash, ok := candidate.snapshotIdentity(run, attempt, nil, nil)
	if !ok || finishedAt.Before(run.updatedAt) {
		return AttemptRecord{}, fmt.Errorf("attempt success requires a candidate and monotonic finish time")
	}
	predecessorTag := attempt.authenticationTag()
	attempt.candidateID = candidate.id
	attempt.candidateHash = candidateHash
	attempt.finishedAt = &finishedAt
	attempt.status = AttemptSucceeded
	attempt.predecessorTag = predecessorTag
	attempt.version++
	return attempt, validateAttempt(attempt)
}

func ValidateRunSuccessor(previous, next RunRecord) error {
	if err := validateRun(previous); err != nil {
		return fmt.Errorf("invalid previous Run: %w", err)
	}
	if err := validateRun(next); err != nil {
		return fmt.Errorf("invalid next Run: %w", err)
	}
	if previous.owner != next.owner || previous.id != next.id || previous.lineageID != next.lineageID || previous.previousRunID != next.previousRunID ||
		previous.authorityGrantID != next.authorityGrantID ||
		previous.conversationID != next.conversationID || previous.requestID != next.requestID || previous.requestHash != next.requestHash ||
		previous.turnID != next.turnID || previous.understandingID != next.understandingID ||
		previous.sourceWorkspace != next.sourceWorkspace ||
		previous.candidateWorkspaceRoot != next.candidateWorkspaceRoot || !previous.createdAt.Equal(next.createdAt) {
		return fmt.Errorf("Run successor changed ownership or immutable identity")
	}
	if next.version != previous.version+1 || next.updatedAt.Before(previous.updatedAt) {
		return fmt.Errorf("Run successor must advance exactly one monotonic version")
	}
	if next.predecessorTag != previous.authenticationTag() {
		return fmt.Errorf("Run successor is not linked to its authenticated predecessor")
	}
	if !slices.Equal(previous.checkpointIDs, next.checkpointIDs) {
		return fmt.Errorf("Run successor changed links without their owner transition")
	}
	deliveryStable := slices.Equal(previous.deliveryRecordIDs, next.deliveryRecordIDs)
	deliveryOffered := len(next.deliveryRecordIDs) == len(previous.deliveryRecordIDs)+1 &&
		slices.Equal(previous.deliveryRecordIDs, next.deliveryRecordIDs[:len(previous.deliveryRecordIDs)])
	if !deliveryStable && !deliveryOffered {
		return fmt.Errorf("Run successor changed Delivery links without one offered candidate")
	}
	actionStable := previous.actionRequestID == next.actionRequestID &&
		previous.actionRequestHash == next.actionRequestHash && previous.actionTurnID == next.actionTurnID
	actionAdvanced := !actionStable && validRequestID(next.actionRequestID) &&
		validDigest(next.actionRequestHash) && validRecordID(next.actionTurnID)
	sameAttempts := slices.Equal(previous.attemptIDs, next.attemptIDs)
	resumedAttempt := previous.status == RunBlocked && next.status == RunRunning &&
		len(next.attemptIDs) == len(previous.attemptIDs)+1 &&
		slices.Equal(previous.attemptIDs, next.attemptIDs[:len(previous.attemptIDs)]) &&
		next.attemptIDs[len(next.attemptIDs)-1] == fmt.Sprintf("attempt-%04d", len(next.attemptIDs))
	resumedVerification := (previous.status == RunBlocked || previous.status == RunCompleted && actionAdvanced) && next.status == RunRunning && sameAttempts
	contractChanged := previous.contractRevisionID != next.contractRevisionID || previous.contractIdentity != next.contractIdentity
	if contractChanged {
		revision, err := strconv.Atoi(strings.TrimPrefix(previous.contractRevisionID, "task-contract-"))
		if err != nil || previous.contractRevisionID != fmt.Sprintf("task-contract-%04d", revision) ||
			next.contractRevisionID != fmt.Sprintf("task-contract-%04d", revision+1) || previous.contractIdentity == next.contractIdentity ||
			!resumedAttempt || !actionAdvanced || next.acceptanceID != "" {
			return fmt.Errorf("task revision requires a correlated resumption and the next contract")
		}
	}
	cancelled := (previous.status == RunRunning || previous.status == RunBlocked) && next.status == RunCancelled && sameAttempts
	switch {
	case previous.status == RunRunning && next.status == RunBlocked && sameAttempts && actionStable:
	case previous.status == RunRunning && next.status == RunCompleted && sameAttempts && actionStable:
	case resumedAttempt && next.blockReason == "" && deliveryStable && (actionStable || actionAdvanced):
	case resumedVerification && next.blockReason == "" && deliveryStable && (actionStable || actionAdvanced):
	case cancelled && next.blockReason == "" && deliveryStable && actionStable:
	default:
		return fmt.Errorf("unsupported Run transition or Attempt chain change")
	}
	return nil
}

func ValidateAttemptSuccessor(previous, next AttemptRecord) error {
	if err := validateAttempt(previous); err != nil {
		return fmt.Errorf("invalid previous Attempt: %w", err)
	}
	if err := validateAttempt(next); err != nil {
		return fmt.Errorf("invalid next Attempt: %w", err)
	}
	resuming := previous.status == AttemptInterrupted && next.status == AttemptRunning
	if previous.owner != next.owner || previous.id != next.id || previous.runLineageID != next.runLineageID ||
		previous.sequence != next.sequence || previous.runID != next.runID ||
		previous.contractRevisionID != next.contractRevisionID || previous.contractIdentity != next.contractIdentity ||
		previous.authorityGrantID != next.authorityGrantID || !previous.startedAt.Equal(next.startedAt) {
		return fmt.Errorf("Attempt successor changed ownership or immutable identity")
	}
	if !resuming && (previous.requestID != next.requestID || previous.requestHash != next.requestHash || previous.turnID != next.turnID) {
		return fmt.Errorf("Attempt closure changed its execution interval or request")
	}
	if resuming && (!validRequestID(next.requestID) || !validDigest(next.requestHash) || !validRecordID(next.turnID)) {
		return fmt.Errorf("Attempt resumption requires a monotonic explicit request")
	}
	if (!resuming && (previous.status != AttemptRunning || next.status == AttemptRunning)) || next.version != previous.version+1 {
		return fmt.Errorf("Attempt successor must close or explicitly resume one version")
	}
	if next.predecessorTag != previous.authenticationTag() {
		return fmt.Errorf("Attempt successor is not linked to its authenticated predecessor")
	}
	return nil
}

func ValidateInitialWork(contract TaskContractRevision, run RunRecord, attempt AttemptRecord) error {
	if err := validateContract(contract); err != nil {
		return fmt.Errorf("invalid initial Task Contract: %w", err)
	}
	if err := validateRun(run); err != nil {
		return fmt.Errorf("invalid initial Run: %w", err)
	}
	if err := validateAttempt(attempt); err != nil {
		return fmt.Errorf("invalid initial Attempt: %w", err)
	}
	if contract.owner != run.owner || run.owner != attempt.owner || contract.runID != run.id ||
		contract.revision != 1 || run.contractRevisionID != contract.id || run.contractIdentity != contract.identity ||
		run.version != 1 || run.status != RunRunning ||
		len(run.attemptIDs) != 1 || run.attemptIDs[0] != attempt.id || attempt.sequence != 1 ||
		attempt.version != 1 || attempt.status != AttemptRunning || attempt.runID != run.id ||
		attempt.runLineageID != run.lineageID || attempt.contractRevisionID != run.contractRevisionID ||
		attempt.contractIdentity != run.contractIdentity || attempt.authorityGrantID != run.authorityGrantID ||
		attempt.startedAt.Before(run.createdAt) {
		return fmt.Errorf("initial work records do not form one AIP-owned chain")
	}
	if run.requestHash != "" && (attempt.requestID != run.requestID || attempt.requestHash != run.requestHash || attempt.turnID != run.turnID) {
		return fmt.Errorf("initial Attempt is not bound to its request")
	}
	return nil
}

func ValidateCurrentAttempt(run RunRecord, attempt AttemptRecord) error {
	if err := validateRun(run); err != nil {
		return fmt.Errorf("invalid Run for new Attempt: %w", err)
	}
	if err := validateAttempt(attempt); err != nil {
		return fmt.Errorf("invalid current Attempt: %w", err)
	}
	expectedRequestID, expectedRequestHash, expectedTurnID := "", "", ""
	if run.requestHash != "" {
		expectedRequestID, expectedRequestHash, expectedTurnID = run.requestID, run.requestHash, run.turnID
	}
	if attempt.sequence > 1 || run.actionRequestID != "" {
		expectedRequestID, expectedRequestHash, expectedTurnID = run.actionRequestID, run.actionRequestHash, run.actionTurnID
	}
	if run.owner != attempt.owner || run.status != RunRunning || len(run.attemptIDs) == 0 ||
		run.attemptIDs[len(run.attemptIDs)-1] != attempt.id || attempt.sequence != len(run.attemptIDs) ||
		attempt.status != AttemptRunning || attempt.runID != run.id ||
		attempt.runLineageID != run.lineageID || attempt.contractRevisionID != run.contractRevisionID ||
		attempt.contractIdentity != run.contractIdentity || attempt.authorityGrantID != run.authorityGrantID ||
		attempt.requestID != expectedRequestID || attempt.requestHash != expectedRequestHash || attempt.turnID != expectedTurnID ||
		attempt.startedAt.Before(run.createdAt) {
		return fmt.Errorf("Attempt does not belong to the current AIP Run")
	}
	return nil
}

func (g *Governor) BlockRun(run RunRecord, reason string, updatedAt time.Time) (RunRecord, error) {
	if err := g.canTransition(run, RunRunning, updatedAt); err != nil {
		return RunRecord{}, err
	}
	if strings.TrimSpace(reason) == "" {
		return RunRecord{}, fmt.Errorf("block reason is required")
	}
	run = cloneRun(run)
	run.predecessorTag = run.authenticationTag()
	run.status = RunBlocked
	run.blockReason = strings.TrimSpace(reason)
	run.updatedAt = updatedAt
	run.version++
	return run, validateRun(run)
}

// ResumeRun reopens one blocked Run and links exactly one fresh Attempt. The
// Task Contract, Authority, lineage, and candidate root remain unchanged.
func (g *Governor) ResumeRun(run RunRecord, updatedAt time.Time) (RunRecord, AttemptRecord, error) {
	return g.resumeRun(run, "", "", "", updatedAt)
}

// ResumeRunForRequest binds the fresh Attempt and the Run successor to the
// exact user action that caused them. The correlation is authenticated work
// state used for idempotent retries; it does not change task meaning or
// Authority.
func (g *Governor) ResumeRunForRequest(run RunRecord, requestID, requestHash, turnID string, updatedAt time.Time) (RunRecord, AttemptRecord, error) {
	if !validRequestID(requestID) || !validDigest(requestHash) || !validRecordID(turnID) {
		return RunRecord{}, AttemptRecord{}, fmt.Errorf("Run resumption requires valid request correlation")
	}
	return g.resumeRun(run, requestID, requestHash, turnID, updatedAt)
}

// ReviseRunForRequest replaces task meaning only at an explicit resumption.
// It preserves Authority, inputs, lineage, history, and the original baseline.
func (g *Governor) ReviseRunForRequest(run RunRecord, previous TaskContractRevision, draft ContractDraft, requestID, requestHash, turnID string, at time.Time) (TaskContractRevision, RunRecord, AttemptRecord, error) {
	if !g.owns(previous.owner) || previous.runID != run.id || previous.id != run.contractRevisionID || previous.identity != run.contractIdentity {
		return TaskContractRevision{}, RunRecord{}, AttemptRecord{}, fmt.Errorf("revision requires the current owned task contract")
	}
	contract, err := g.newTaskContract(run.id, previous.revision+1, draft, previous.inputs, at)
	if err != nil {
		return TaskContractRevision{}, RunRecord{}, AttemptRecord{}, err
	}
	resumed, attempt, err := g.ResumeRunForRequest(run, requestID, requestHash, turnID, at)
	if err != nil {
		return TaskContractRevision{}, RunRecord{}, AttemptRecord{}, err
	}
	resumed.contractRevisionID, resumed.contractIdentity = contract.id, contract.identity
	attempt.contractRevisionID, attempt.contractIdentity = contract.id, contract.identity
	if err := ValidateTaskRevision(previous, contract, run, resumed); err != nil {
		return TaskContractRevision{}, RunRecord{}, AttemptRecord{}, err
	}
	return contract, resumed, attempt, nil
}

func ValidateTaskRevision(previous, next TaskContractRevision, before, after RunRecord) error {
	if err := ValidateRunSuccessor(before, after); err != nil {
		return err
	}
	if err := validateContract(previous); err != nil {
		return err
	}
	if err := validateContract(next); err != nil {
		return err
	}
	if previous.owner != before.owner || next.owner != before.owner || previous.runID != before.id || next.runID != before.id ||
		previous.id != before.contractRevisionID || previous.identity != before.contractIdentity ||
		next.id != after.contractRevisionID || next.identity != after.contractIdentity || next.revision != previous.revision+1 ||
		!slices.Equal(previous.inputs, next.inputs) || !next.createdAt.Equal(after.updatedAt) {
		return fmt.Errorf("task revision does not match the authorized work transition")
	}
	return nil
}

func (g *Governor) resumeRun(run RunRecord, requestID, requestHash, turnID string, updatedAt time.Time) (RunRecord, AttemptRecord, error) {
	if err := g.canTransition(run, RunBlocked, updatedAt); err != nil {
		return RunRecord{}, AttemptRecord{}, err
	}
	run = cloneRun(run)
	run.predecessorTag = run.authenticationTag()
	sequence := len(run.attemptIDs) + 1
	run.attemptIDs = append(run.attemptIDs, fmt.Sprintf("attempt-%04d", sequence))
	run.acceptanceID = ""
	run.status = RunRunning
	run.blockReason = ""
	if requestID != "" {
		run.actionRequestID, run.actionRequestHash, run.actionTurnID = requestID, requestHash, turnID
	}
	run.updatedAt = updatedAt
	run.version++
	if err := validateRun(run); err != nil {
		return RunRecord{}, AttemptRecord{}, err
	}
	attempt, err := g.NewAttempt(run, sequence, updatedAt)
	if err != nil {
		return RunRecord{}, AttemptRecord{}, err
	}
	return run, attempt, nil
}

// ResumeVerification reopens a blocked Run whose current Attempt already
// produced a sealed candidate. It does not create another implementation
// Attempt or authorize Worker execution.
func (g *Governor) ResumeVerification(run RunRecord, attempt AttemptRecord, updatedAt time.Time) (RunRecord, error) {
	return g.resumeCurrentAttempt(run, attempt, AttemptSucceeded, "", "", "", updatedAt)
}

// ResumeVerificationForRequest authenticates the user action that retried
// verification without creating another implementation Attempt.
func (g *Governor) ResumeVerificationForRequest(run RunRecord, attempt AttemptRecord, requestID, requestHash, turnID string, updatedAt time.Time) (RunRecord, error) {
	if !validRequestID(requestID) || !validDigest(requestHash) || !validRecordID(turnID) {
		return RunRecord{}, fmt.Errorf("verification resumption requires valid request correlation")
	}
	return g.resumeCurrentAttempt(run, attempt, AttemptSucceeded, requestID, requestHash, turnID, updatedAt)
}

// ResumeExecutionForRequest continues an interrupted implementation rather than
// allocating another Attempt and moving its working files.
func (g *Governor) ResumeExecutionForRequest(run RunRecord, attempt AttemptRecord, requestID, requestHash, turnID string, at time.Time) (RunRecord, AttemptRecord, error) {
	if !validRequestID(requestID) || !validDigest(requestHash) || !validRecordID(turnID) {
		return RunRecord{}, AttemptRecord{}, fmt.Errorf("execution resumption requires valid request correlation")
	}
	resumed, err := g.resumeCurrentAttempt(run, attempt, AttemptInterrupted, requestID, requestHash, turnID, at)
	if err != nil {
		return RunRecord{}, AttemptRecord{}, err
	}
	if at.Before(*attempt.finishedAt) {
		return RunRecord{}, AttemptRecord{}, fmt.Errorf("execution resumption precedes the interruption")
	}
	resumed.acceptanceID = ""
	previous := attempt
	attempt.predecessorTag = previous.authenticationTag()
	attempt.status, attempt.interruption, attempt.finishedAt = AttemptRunning, "", nil
	attempt.requestID, attempt.requestHash, attempt.turnID = requestID, requestHash, turnID
	attempt.version++
	if err := ValidateAttemptSuccessor(previous, attempt); err != nil {
		return RunRecord{}, AttemptRecord{}, err
	}
	return resumed, attempt, ValidateCurrentAttempt(resumed, attempt)
}

func (g *Governor) resumeCurrentAttempt(run RunRecord, attempt AttemptRecord, status AttemptStatus, requestID, requestHash, turnID string, updatedAt time.Time) (RunRecord, error) {
	from := RunBlocked
	if run.status == RunCompleted && status == AttemptSucceeded && requestID != "" {
		from = RunCompleted // Explicit review of the same sealed result; never rerun implementation.
	}
	if err := g.canTransition(run, from, updatedAt); err != nil {
		return RunRecord{}, err
	}
	if !g.owns(attempt.owner) || attempt.status != status || len(run.attemptIDs) == 0 ||
		run.attemptIDs[len(run.attemptIDs)-1] != attempt.id || attempt.runID != run.id ||
		attempt.runLineageID != run.lineageID || attempt.contractRevisionID != run.contractRevisionID ||
		attempt.contractIdentity != run.contractIdentity || attempt.authorityGrantID != run.authorityGrantID {
		return RunRecord{}, fmt.Errorf("resumption requires the current owned Attempt with status %q", status)
	}
	run = cloneRun(run)
	run.predecessorTag = run.authenticationTag()
	run.status = RunRunning
	run.blockReason = ""
	if requestID != "" {
		run.actionRequestID, run.actionRequestHash, run.actionTurnID = requestID, requestHash, turnID
	}
	run.updatedAt = updatedAt
	run.version++
	return run, validateRun(run)
}

// CompleteRun records that AIP accepted the current candidate. The caller must
// supply the authenticated Acceptance record ID; Worker output is never an
// input to this transition.
func (g *Governor) CompleteRun(run RunRecord, acceptanceID string, updatedAt time.Time) (RunRecord, error) {
	if err := g.canTransition(run, RunRunning, updatedAt); err != nil {
		return RunRecord{}, err
	}
	if !validRecordID(acceptanceID) {
		return RunRecord{}, fmt.Errorf("valid Acceptance id is required")
	}
	run = cloneRun(run)
	run.predecessorTag = run.authenticationTag()
	run.status = RunCompleted
	run.acceptanceID = acceptanceID
	run.updatedAt = updatedAt
	run.version++
	return run, validateRun(run)
}

// AttachOutcome links the latest assessment and the candidate's independent
// Delivery to the same unpublished Run transition. Reverification reuses the
// Delivery; it does not repeat application or erase its recorded effects.
func (g *Governor) AttachOutcome(run RunRecord, acceptanceID, deliveryID string) (RunRecord, error) {
	if !g.owns(run.owner) {
		return RunRecord{}, fmt.Errorf("run belongs to another Governor")
	}
	if run.status != RunCompleted && run.status != RunBlocked {
		return RunRecord{}, fmt.Errorf("Run must be completed or blocked before offering a candidate")
	}
	if !validRecordID(deliveryID) || !validRecordID(acceptanceID) {
		return RunRecord{}, fmt.Errorf("valid Acceptance and Delivery ids are required")
	}
	run = cloneRun(run)
	run.acceptanceID = acceptanceID
	for index, existing := range run.deliveryRecordIDs {
		if existing == deliveryID {
			if index != len(run.deliveryRecordIDs)-1 {
				return RunRecord{}, fmt.Errorf("cannot restore an older Delivery as current")
			}
			return run, validateRun(run)
		}
	}
	run.deliveryRecordIDs = append(run.deliveryRecordIDs, deliveryID)
	return run, validateRun(run)
}

// CancelRun records an explicit user cancellation. It changes the AIP Run
// lifecycle only; stopping a currently executing Worker is handled separately.
func (g *Governor) CancelRun(run RunRecord, reason string, updatedAt time.Time) (RunRecord, error) {
	if !g.owns(run.owner) {
		return RunRecord{}, fmt.Errorf("run belongs to another Governor")
	}
	if run.status != RunRunning && run.status != RunBlocked {
		return RunRecord{}, fmt.Errorf("run %q cannot be cancelled from %q", run.id, run.status)
	}
	if strings.TrimSpace(reason) == "" || updatedAt.Before(run.updatedAt) {
		return RunRecord{}, fmt.Errorf("Run cancellation requires a reason and monotonic update time")
	}
	run = cloneRun(run)
	run.predecessorTag = run.authenticationTag()
	run.status = RunCancelled
	run.blockReason = ""
	run.terminalReason = strings.TrimSpace(reason)
	run.updatedAt = updatedAt
	run.version++
	return run, validateRun(run)
}

func (g *Governor) canTransition(run RunRecord, from RunStatus, updatedAt time.Time) error {
	if !g.owns(run.owner) {
		return fmt.Errorf("run belongs to another Governor")
	}
	if run.status != from {
		return fmt.Errorf("run %q is %q, not %q", run.id, run.status, from)
	}
	if updatedAt.Before(run.updatedAt) {
		return fmt.Errorf("run update time cannot move backwards")
	}
	return nil
}

func cloneRun(run RunRecord) RunRecord {
	run.attemptIDs = append([]string(nil), run.attemptIDs...)
	run.checkpointIDs = append([]string(nil), run.checkpointIDs...)
	run.deliveryRecordIDs = append([]string(nil), run.deliveryRecordIDs...)
	return run
}
