package work

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"reasonix/internal/aip/recordauth"
)

type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunBlocked   RunStatus = "blocked"
	RunFailed    RunStatus = "failed"
	RunCancelled RunStatus = "cancelled"
	RunCompleted RunStatus = "completed"
)

type AttemptStatus string

const (
	AttemptRunning     AttemptStatus = "running"
	AttemptInterrupted AttemptStatus = "interrupted"
	AttemptFailed      AttemptStatus = "failed"
	AttemptSucceeded   AttemptStatus = "succeeded"
)

// Governor is the only object that can create, restore, or transition work
// records. A Run created by one Governor cannot be transitioned by another.
// Execution runtimes receive record snapshots and IDs, never this object.
type Governor struct {
	identity *recordauth.Owner
}

func NewGovernor() *Governor {
	return &Governor{identity: recordauth.NewOwner()}
}

func NewGovernorWithOwner(owner *recordauth.Owner) (*Governor, error) {
	if owner == nil || owner.ID() == "" {
		return nil, fmt.Errorf("persisted work owner is required")
	}
	return &Governor{identity: owner}, nil
}

func (g *Governor) owns(identity *recordauth.Owner) bool {
	return g != nil && g.identity != nil && g.identity.Owns(identity)
}

type TaskContractRevision struct {
	owner     *recordauth.Owner
	id        string
	identity  string
	runID     string
	revision  int
	draft     ContractDraft
	inputs    []InputArtifact
	createdAt time.Time
}

func (g *Governor) NewTaskContractRevision(runID string, revision int, draft ContractDraft, createdAt time.Time) (TaskContractRevision, error) {
	return g.NewTaskContractRevisionWithInputs(runID, revision, draft, nil, createdAt)
}

func (g *Governor) NewTaskContractRevisionWithInputs(runID string, revision int, draft ContractDraft, inputs []InputArtifact, createdAt time.Time) (TaskContractRevision, error) {
	if g == nil || g.identity == nil {
		return TaskContractRevision{}, fmt.Errorf("work governor is required")
	}
	if !validRecordID(runID) || revision != 1 || createdAt.IsZero() {
		return TaskContractRevision{}, fmt.Errorf("valid run id, initial revision 1, and creation time are required")
	}
	if err := ValidateDraft(draft); err != nil {
		return TaskContractRevision{}, err
	}
	if err := validateInputArtifacts(inputs); err != nil {
		return TaskContractRevision{}, err
	}
	record := TaskContractRevision{
		owner: g.identity, id: fmt.Sprintf("task-contract-%04d", revision), runID: runID,
		revision: revision, draft: cloneContractDraft(draft), inputs: cloneInputs(inputs), createdAt: createdAt,
	}
	record.identity = contractIdentity(record)
	return record, nil
}

func (r TaskContractRevision) ID() string           { return r.id }
func (r TaskContractRevision) Identity() string     { return r.identity }
func (r TaskContractRevision) RunID() string        { return r.runID }
func (r TaskContractRevision) Revision() int        { return r.revision }
func (r TaskContractRevision) CreatedAt() time.Time { return r.createdAt }
func (r TaskContractRevision) Draft() ContractDraft { return cloneContractDraft(r.draft) }
func (r TaskContractRevision) Inputs() []InputArtifact {
	return cloneInputs(r.inputs)
}

type contractWire struct {
	GovernorID string          `json:"governor_id"`
	ID         string          `json:"id"`
	Identity   string          `json:"identity"`
	RunID      string          `json:"run_id"`
	Revision   int             `json:"revision"`
	Draft      ContractDraft   `json:"draft"`
	Inputs     []InputArtifact `json:"inputs,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	AuthTag    string          `json:"auth_tag"`
}

func (r TaskContractRevision) MarshalJSON() ([]byte, error) {
	if err := validateContract(r); err != nil {
		return nil, err
	}
	wire := contractWire{
		GovernorID: r.owner.ID(), ID: r.id, Identity: r.identity, RunID: r.runID, Revision: r.revision,
		Draft: cloneContractDraft(r.draft), Inputs: cloneInputs(r.inputs), CreatedAt: r.createdAt,
	}
	wire.AuthTag = signWire(r.owner, wire)
	return json.Marshal(wire)
}

func (*TaskContractRevision) UnmarshalJSON([]byte) error {
	return fmt.Errorf("task contract revisions must be restored by their Governor")
}

func (g *Governor) RestoreTaskContractRevision(data []byte) (TaskContractRevision, error) {
	if g == nil || g.identity == nil {
		return TaskContractRevision{}, fmt.Errorf("work governor is required")
	}
	var wire contractWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return TaskContractRevision{}, err
	}
	if wire.GovernorID != g.identity.ID() {
		return TaskContractRevision{}, fmt.Errorf("task contract belongs to another Governor")
	}
	if !verifyWire(g.identity, wire.AuthTag, wire) {
		return TaskContractRevision{}, fmt.Errorf("task contract authentication failed")
	}
	record := TaskContractRevision{
		owner: g.identity, id: wire.ID, identity: wire.Identity, runID: wire.RunID, revision: wire.Revision,
		draft: cloneContractDraft(wire.Draft), inputs: cloneInputs(wire.Inputs), createdAt: wire.CreatedAt,
	}
	if err := validateContract(record); err != nil {
		return TaskContractRevision{}, err
	}
	return record, nil
}

type NewRunParams struct {
	ID                     string
	ConversationID         string
	RequestID              string
	RequestHash            string
	TurnID                 string
	UnderstandingID        string
	ContractRevision       TaskContractRevision
	AuthorityGrantID       string
	SourceWorkspace        string
	CandidateWorkspaceRoot string
	CreatedAt              time.Time
}

type RunRecord struct {
	owner                  *recordauth.Owner
	id                     string
	lineageID              string
	contractRevisionID     string
	contractIdentity       string
	authorityGrantID       string
	conversationID         string
	requestID              string
	requestHash            string
	turnID                 string
	actionRequestID        string
	actionRequestHash      string
	actionTurnID           string
	understandingID        string
	attemptIDs             []string
	checkpointIDs          []string
	deliveryRecordIDs      []string
	sourceWorkspace        string
	candidateWorkspaceRoot string
	acceptanceID           string
	blockReason            string
	terminalReason         string
	createdAt              time.Time
	updatedAt              time.Time
	version                uint64
	predecessorTag         string
	status                 RunStatus
}

func (g *Governor) NewRun(params NewRunParams) (RunRecord, error) {
	if !g.owns(params.ContractRevision.owner) {
		return RunRecord{}, fmt.Errorf("run and task contract must share one Governor")
	}
	for label, id := range map[string]string{
		"run": params.ID, "authority grant": params.AuthorityGrantID,
	} {
		if !validRecordID(id) {
			return RunRecord{}, fmt.Errorf("invalid %s id %q", label, id)
		}
	}
	if params.ContractRevision.runID != params.ID {
		return RunRecord{}, fmt.Errorf("task contract belongs to another run")
	}
	if params.CreatedAt.IsZero() {
		return RunRecord{}, fmt.Errorf("run creation time is required")
	}
	if params.CandidateWorkspaceRoot == "" || !filepath.IsAbs(params.CandidateWorkspaceRoot) ||
		filepath.Clean(params.CandidateWorkspaceRoot) != params.CandidateWorkspaceRoot {
		return RunRecord{}, fmt.Errorf("candidate workspace root must be an absolute clean path")
	}
	if params.SourceWorkspace != "" && (!filepath.IsAbs(params.SourceWorkspace) || filepath.Clean(params.SourceWorkspace) != params.SourceWorkspace) {
		return RunRecord{}, fmt.Errorf("source workspace must be an absolute clean path")
	}
	run := RunRecord{
		owner: g.identity, id: params.ID, lineageID: newOpaqueID("run-lineage"),
		contractRevisionID: params.ContractRevision.id, contractIdentity: params.ContractRevision.identity,
		authorityGrantID: params.AuthorityGrantID, attemptIDs: []string{"attempt-0001"},
		conversationID: params.ConversationID, requestID: params.RequestID, requestHash: params.RequestHash,
		turnID: params.TurnID, understandingID: params.UnderstandingID,
		sourceWorkspace: params.SourceWorkspace, candidateWorkspaceRoot: params.CandidateWorkspaceRoot,
		createdAt: params.CreatedAt, updatedAt: params.CreatedAt, version: 1, status: RunRunning,
	}
	return run, validateRun(run)
}

func (r RunRecord) ID() string                     { return r.id }
func (r RunRecord) LineageID() string              { return r.lineageID }
func (r RunRecord) ContractRevisionID() string     { return r.contractRevisionID }
func (r RunRecord) ContractIdentity() string       { return r.contractIdentity }
func (r RunRecord) AuthorityGrantID() string       { return r.authorityGrantID }
func (r RunRecord) ConversationID() string         { return r.conversationID }
func (r RunRecord) RequestID() string              { return r.requestID }
func (r RunRecord) RequestHash() string            { return r.requestHash }
func (r RunRecord) TurnID() string                 { return r.turnID }
func (r RunRecord) ActionRequestID() string        { return r.actionRequestID }
func (r RunRecord) ActionRequestHash() string      { return r.actionRequestHash }
func (r RunRecord) ActionTurnID() string           { return r.actionTurnID }
func (r RunRecord) UnderstandingID() string        { return r.understandingID }
func (r RunRecord) SourceWorkspace() string        { return r.sourceWorkspace }
func (r RunRecord) CandidateWorkspaceRoot() string { return r.candidateWorkspaceRoot }
func (r RunRecord) AcceptanceID() string           { return r.acceptanceID }
func (r RunRecord) BlockReason() string            { return r.blockReason }
func (r RunRecord) TerminalReason() string         { return r.terminalReason }
func (r RunRecord) CreatedAt() time.Time           { return r.createdAt }
func (r RunRecord) UpdatedAt() time.Time           { return r.updatedAt }
func (r RunRecord) Version() uint64                { return r.version }
func (r RunRecord) Status() RunStatus              { return r.status }
func (r RunRecord) AttemptIDs() []string           { return append([]string(nil), r.attemptIDs...) }
func (r RunRecord) CheckpointIDs() []string        { return append([]string(nil), r.checkpointIDs...) }
func (r RunRecord) DeliveryRecordIDs() []string    { return append([]string(nil), r.deliveryRecordIDs...) }

type runWire struct {
	GovernorID             string    `json:"governor_id"`
	ID                     string    `json:"id"`
	LineageID              string    `json:"lineage_id"`
	ContractRevisionID     string    `json:"contract_revision_id"`
	ContractIdentity       string    `json:"contract_identity"`
	AuthorityGrantID       string    `json:"authority_grant_id"`
	ConversationID         string    `json:"conversation_id,omitempty"`
	RequestID              string    `json:"request_id,omitempty"`
	RequestHash            string    `json:"request_hash,omitempty"`
	TurnID                 string    `json:"turn_id,omitempty"`
	ActionRequestID        string    `json:"action_request_id,omitempty"`
	ActionRequestHash      string    `json:"action_request_hash,omitempty"`
	ActionTurnID           string    `json:"action_turn_id,omitempty"`
	UnderstandingID        string    `json:"understanding_id,omitempty"`
	AttemptIDs             []string  `json:"attempt_ids"`
	CheckpointIDs          []string  `json:"checkpoint_ids,omitempty"`
	DeliveryRecordIDs      []string  `json:"delivery_record_ids,omitempty"`
	SourceWorkspace        string    `json:"source_workspace,omitempty"`
	CandidateWorkspaceRoot string    `json:"candidate_workspace_root,omitempty"`
	AcceptanceID           string    `json:"acceptance_id,omitempty"`
	BlockReason            string    `json:"block_reason,omitempty"`
	TerminalReason         string    `json:"terminal_reason,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
	Version                uint64    `json:"version"`
	PredecessorTag         string    `json:"predecessor_tag,omitempty"`
	Status                 RunStatus `json:"status"`
	AuthTag                string    `json:"auth_tag"`
}

func (r RunRecord) MarshalJSON() ([]byte, error) {
	if err := validateRun(r); err != nil {
		return nil, err
	}
	wire := runWire{
		GovernorID: r.owner.ID(), ID: r.id, LineageID: r.lineageID,
		ContractRevisionID: r.contractRevisionID, ContractIdentity: r.contractIdentity,
		AuthorityGrantID: r.authorityGrantID,
		ConversationID:   r.conversationID, RequestID: r.requestID, RequestHash: r.requestHash,
		TurnID: r.turnID, UnderstandingID: r.understandingID,
		ActionRequestID: r.actionRequestID, ActionRequestHash: r.actionRequestHash, ActionTurnID: r.actionTurnID,
		AttemptIDs: r.AttemptIDs(), CheckpointIDs: r.CheckpointIDs(),
		DeliveryRecordIDs: r.DeliveryRecordIDs(), SourceWorkspace: r.sourceWorkspace, CandidateWorkspaceRoot: r.candidateWorkspaceRoot,
		AcceptanceID: r.acceptanceID, BlockReason: r.blockReason, TerminalReason: r.terminalReason,
		CreatedAt: r.createdAt, UpdatedAt: r.updatedAt, Version: r.version,
		PredecessorTag: r.predecessorTag, Status: r.status,
	}
	wire.AuthTag = signWire(r.owner, wire)
	return json.Marshal(wire)
}

func (*RunRecord) UnmarshalJSON([]byte) error {
	return fmt.Errorf("run records must be restored by their Governor")
}

func (g *Governor) RestoreRun(data []byte) (RunRecord, error) {
	if g == nil || g.identity == nil {
		return RunRecord{}, fmt.Errorf("work governor is required")
	}
	var wire runWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return RunRecord{}, err
	}
	if wire.GovernorID != g.identity.ID() {
		return RunRecord{}, fmt.Errorf("run belongs to another Governor")
	}
	if !verifyWire(g.identity, wire.AuthTag, wire) {
		return RunRecord{}, fmt.Errorf("run authentication failed")
	}
	run := RunRecord{
		owner: g.identity, id: wire.ID, lineageID: wire.LineageID,
		contractRevisionID: wire.ContractRevisionID, contractIdentity: wire.ContractIdentity,
		authorityGrantID: wire.AuthorityGrantID, attemptIDs: append([]string(nil), wire.AttemptIDs...),
		conversationID: wire.ConversationID, requestID: wire.RequestID, requestHash: wire.RequestHash,
		turnID: wire.TurnID, understandingID: wire.UnderstandingID,
		actionRequestID: wire.ActionRequestID, actionRequestHash: wire.ActionRequestHash, actionTurnID: wire.ActionTurnID,
		checkpointIDs:     append([]string(nil), wire.CheckpointIDs...),
		deliveryRecordIDs: append([]string(nil), wire.DeliveryRecordIDs...),
		sourceWorkspace:   wire.SourceWorkspace, candidateWorkspaceRoot: wire.CandidateWorkspaceRoot, acceptanceID: wire.AcceptanceID,
		blockReason: wire.BlockReason, terminalReason: wire.TerminalReason,
		createdAt: wire.CreatedAt, updatedAt: wire.UpdatedAt, version: wire.Version,
		predecessorTag: wire.PredecessorTag, status: wire.Status,
	}
	if err := validateRun(run); err != nil {
		return RunRecord{}, err
	}
	return run, nil
}

type AttemptRecord struct {
	owner              *recordauth.Owner
	id                 string
	runLineageID       string
	sequence           int
	runID              string
	contractRevisionID string
	contractIdentity   string
	authorityGrantID   string
	candidateID        string
	candidateHash      string
	failure            string
	interruption       string
	requestID          string
	requestHash        string
	turnID             string
	startedAt          time.Time
	finishedAt         *time.Time
	version            uint64
	predecessorTag     string
	status             AttemptStatus
}

func (g *Governor) NewAttempt(run RunRecord, sequence int, startedAt time.Time) (AttemptRecord, error) {
	if !g.owns(run.owner) {
		return AttemptRecord{}, fmt.Errorf("attempt and run must share one Governor")
	}
	if sequence <= 0 || startedAt.IsZero() || startedAt.Before(run.createdAt) {
		return AttemptRecord{}, fmt.Errorf("positive attempt sequence and start time are required")
	}
	id := fmt.Sprintf("attempt-%04d", sequence)
	linked := false
	for _, candidate := range run.attemptIDs {
		linked = linked || candidate == id
	}
	if !linked {
		return AttemptRecord{}, fmt.Errorf("attempt %q is not linked from run %q", id, run.id)
	}
	attempt := AttemptRecord{
		owner: g.identity, id: id, runLineageID: run.lineageID, sequence: sequence, runID: run.id,
		contractRevisionID: run.contractRevisionID, contractIdentity: run.contractIdentity,
		authorityGrantID: run.authorityGrantID,
		startedAt:        startedAt, version: 1, status: AttemptRunning,
	}
	if sequence == 1 && run.requestHash != "" {
		attempt.requestID, attempt.requestHash, attempt.turnID = run.requestID, run.requestHash, run.turnID
	} else if sequence > 1 && run.actionRequestHash != "" {
		attempt.requestID, attempt.requestHash, attempt.turnID = run.actionRequestID, run.actionRequestHash, run.actionTurnID
	}
	return attempt, validateAttempt(attempt)
}

func (a AttemptRecord) ID() string                 { return a.id }
func (a AttemptRecord) RunLineageID() string       { return a.runLineageID }
func (a AttemptRecord) Sequence() int              { return a.sequence }
func (a AttemptRecord) RunID() string              { return a.runID }
func (a AttemptRecord) ContractRevisionID() string { return a.contractRevisionID }
func (a AttemptRecord) ContractIdentity() string   { return a.contractIdentity }
func (a AttemptRecord) AuthorityGrantID() string   { return a.authorityGrantID }
func (a AttemptRecord) CandidateID() string        { return a.candidateID }
func (a AttemptRecord) CandidateHash() string      { return a.candidateHash }
func (a AttemptRecord) Failure() string            { return a.failure }
func (a AttemptRecord) Interruption() string       { return a.interruption }
func (a AttemptRecord) RequestID() string          { return a.requestID }
func (a AttemptRecord) RequestHash() string        { return a.requestHash }
func (a AttemptRecord) TurnID() string             { return a.turnID }
func (a AttemptRecord) StartedAt() time.Time       { return a.startedAt }
func (a AttemptRecord) Version() uint64            { return a.version }
func (a AttemptRecord) Status() AttemptStatus      { return a.status }
func (a AttemptRecord) FinishedAt() *time.Time {
	if a.finishedAt == nil {
		return nil
	}
	value := *a.finishedAt
	return &value
}

type attemptWire struct {
	GovernorID         string        `json:"governor_id"`
	ID                 string        `json:"id"`
	RunLineageID       string        `json:"run_lineage_id"`
	Sequence           int           `json:"sequence"`
	RunID              string        `json:"run_id"`
	ContractRevisionID string        `json:"contract_revision_id"`
	ContractIdentity   string        `json:"contract_identity"`
	AuthorityGrantID   string        `json:"authority_grant_id"`
	CandidateID        string        `json:"candidate_id,omitempty"`
	CandidateHash      string        `json:"candidate_hash,omitempty"`
	Failure            string        `json:"failure,omitempty"`
	Interruption       string        `json:"interruption,omitempty"`
	RequestID          string        `json:"request_id,omitempty"`
	RequestHash        string        `json:"request_hash,omitempty"`
	TurnID             string        `json:"turn_id,omitempty"`
	StartedAt          time.Time     `json:"started_at"`
	FinishedAt         *time.Time    `json:"finished_at,omitempty"`
	Version            uint64        `json:"version"`
	PredecessorTag     string        `json:"predecessor_tag,omitempty"`
	Status             AttemptStatus `json:"status"`
	AuthTag            string        `json:"auth_tag"`
}

func (a AttemptRecord) MarshalJSON() ([]byte, error) {
	if err := validateAttempt(a); err != nil {
		return nil, err
	}
	wire := attemptWire{
		GovernorID: a.owner.ID(), ID: a.id, RunLineageID: a.runLineageID, Sequence: a.sequence,
		RunID: a.runID, ContractRevisionID: a.contractRevisionID, ContractIdentity: a.contractIdentity,
		AuthorityGrantID: a.authorityGrantID, CandidateID: a.candidateID, CandidateHash: a.candidateHash,
		Failure: a.failure, Interruption: a.interruption,
		RequestID: a.requestID, RequestHash: a.requestHash, TurnID: a.turnID,
		StartedAt: a.startedAt, FinishedAt: a.FinishedAt(), Version: a.version,
		PredecessorTag: a.predecessorTag, Status: a.status,
	}
	wire.AuthTag = signWire(a.owner, wire)
	return json.Marshal(wire)
}

func (*AttemptRecord) UnmarshalJSON([]byte) error {
	return fmt.Errorf("attempt records must be restored by their Governor")
}

func (g *Governor) RestoreAttempt(data []byte) (AttemptRecord, error) {
	if g == nil || g.identity == nil {
		return AttemptRecord{}, fmt.Errorf("work governor is required")
	}
	var wire attemptWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return AttemptRecord{}, err
	}
	if wire.GovernorID != g.identity.ID() {
		return AttemptRecord{}, fmt.Errorf("attempt belongs to another Governor")
	}
	if !verifyWire(g.identity, wire.AuthTag, wire) {
		return AttemptRecord{}, fmt.Errorf("attempt authentication failed")
	}
	attempt := AttemptRecord{
		owner: g.identity, id: wire.ID, runLineageID: wire.RunLineageID, sequence: wire.Sequence,
		runID: wire.RunID, contractRevisionID: wire.ContractRevisionID, contractIdentity: wire.ContractIdentity,
		authorityGrantID: wire.AuthorityGrantID, candidateID: wire.CandidateID,
		candidateHash: wire.CandidateHash, failure: wire.Failure, interruption: wire.Interruption,
		requestID: wire.RequestID, requestHash: wire.RequestHash, turnID: wire.TurnID, startedAt: wire.StartedAt,
		finishedAt: wire.FinishedAt, version: wire.Version, predecessorTag: wire.PredecessorTag,
		status: wire.Status,
	}
	if err := validateAttempt(attempt); err != nil {
		return AttemptRecord{}, err
	}
	return attempt, nil
}

func cloneContractDraft(draft ContractDraft) ContractDraft {
	draft.ObservableResults = append([]string(nil), draft.ObservableResults...)
	draft.Constraints = append([]string(nil), draft.Constraints...)
	draft.NonGoals = append([]string(nil), draft.NonGoals...)
	draft.UnresolvedDecisions = append([]string(nil), draft.UnresolvedDecisions...)
	return draft
}

type contractIdentityWire struct {
	GovernorID string          `json:"governor_id"`
	RunID      string          `json:"run_id"`
	Revision   int             `json:"revision"`
	Draft      ContractDraft   `json:"draft"`
	Inputs     []InputArtifact `json:"inputs,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

func contractIdentity(record TaskContractRevision) string {
	payload := contractIdentityWire{
		GovernorID: record.owner.ID(),
		RunID:      record.runID,
		Revision:   record.revision,
		Draft:      cloneContractDraft(record.draft),
		Inputs:     cloneInputs(record.inputs),
		CreatedAt:  record.createdAt,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		panic(fmt.Sprintf("encode task contract identity: %v", err))
	}
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:])
}

func newOpaqueID(prefix string) string {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		panic(fmt.Sprintf("create AIP record identity: %v", err))
	}
	return prefix + "-" + hex.EncodeToString(token[:])
}

func (r RunRecord) authenticationTag() string {
	wire := runWire{
		GovernorID: r.owner.ID(), ID: r.id, LineageID: r.lineageID,
		ContractRevisionID: r.contractRevisionID, ContractIdentity: r.contractIdentity,
		AuthorityGrantID: r.authorityGrantID, AttemptIDs: r.AttemptIDs(),
		ConversationID: r.conversationID, RequestID: r.requestID, RequestHash: r.requestHash,
		TurnID: r.turnID, UnderstandingID: r.understandingID,
		ActionRequestID: r.actionRequestID, ActionRequestHash: r.actionRequestHash, ActionTurnID: r.actionTurnID,
		CheckpointIDs: r.CheckpointIDs(), DeliveryRecordIDs: r.DeliveryRecordIDs(),
		SourceWorkspace: r.sourceWorkspace, CandidateWorkspaceRoot: r.candidateWorkspaceRoot, AcceptanceID: r.acceptanceID,
		BlockReason: r.blockReason, TerminalReason: r.terminalReason, CreatedAt: r.createdAt,
		UpdatedAt: r.updatedAt, Version: r.version, PredecessorTag: r.predecessorTag, Status: r.status,
	}
	return signWire(r.owner, wire)
}

func (a AttemptRecord) authenticationTag() string {
	wire := attemptWire{
		GovernorID: a.owner.ID(), ID: a.id, RunLineageID: a.runLineageID, Sequence: a.sequence,
		RunID: a.runID, ContractRevisionID: a.contractRevisionID, ContractIdentity: a.contractIdentity,
		AuthorityGrantID: a.authorityGrantID, CandidateID: a.candidateID, CandidateHash: a.candidateHash,
		Failure: a.failure, Interruption: a.interruption,
		RequestID: a.requestID, RequestHash: a.requestHash, TurnID: a.turnID,
		StartedAt: a.startedAt, FinishedAt: a.FinishedAt(), Version: a.version,
		PredecessorTag: a.predecessorTag, Status: a.status,
	}
	return signWire(a.owner, wire)
}

func signWire(identity *recordauth.Owner, wire any) string {
	data, err := wireWithoutAuthTag(wire)
	if err != nil {
		panic(fmt.Sprintf("encode authenticated AIP record: %v", err))
	}
	return identity.Sign(data)
}

func verifyWire(identity *recordauth.Owner, tag string, wire any) bool {
	if !validDigest(tag) {
		return false
	}
	data, err := wireWithoutAuthTag(wire)
	if err != nil {
		return false
	}
	return identity.Verify(tag, data)
}

func wireWithoutAuthTag(wire any) ([]byte, error) {
	switch value := wire.(type) {
	case contractWire:
		value.AuthTag = ""
		return json.Marshal(value)
	case runWire:
		value.AuthTag = ""
		return json.Marshal(value)
	case attemptWire:
		value.AuthTag = ""
		return json.Marshal(value)
	default:
		return nil, fmt.Errorf("unsupported authenticated record %T", wire)
	}
}

func validRecordID(id string) bool {
	if id == "" || strings.TrimSpace(id) != id || id == "." || id == ".." || strings.HasSuffix(id, ".") {
		return false
	}
	for _, char := range id {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') ||
			char == '-' || char == '_' || char == '.' {
			continue
		}
		return false
	}
	return true
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 512 || !utf8.ValidString(id) {
		return false
	}
	for _, char := range id {
		if unicode.IsControl(char) {
			return false
		}
	}
	return true
}

func validateContract(record TaskContractRevision) error {
	if record.owner == nil || record.owner.ID() == "" || !validRecordID(record.id) || !validRecordID(record.runID) ||
		record.revision <= 0 || record.id != fmt.Sprintf("task-contract-%04d", record.revision) || record.createdAt.IsZero() ||
		record.identity != contractIdentity(record) {
		return fmt.Errorf("invalid task contract revision")
	}
	if err := ValidateDraft(record.draft); err != nil {
		return err
	}
	return validateInputArtifacts(record.inputs)
}

func validateRun(run RunRecord) error {
	correlationFields := []string{run.conversationID, run.requestID, run.turnID}
	correlated := false
	for _, value := range correlationFields {
		correlated = correlated || strings.TrimSpace(value) != ""
	}
	if correlated {
		for _, value := range correlationFields {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("correlated run requires conversation, request, and turn IDs")
			}
		}
	}
	if run.requestHash != "" && !validDigest(run.requestHash) {
		return fmt.Errorf("invalid Run request hash")
	}
	actionFields := []string{run.actionRequestID, run.actionRequestHash, run.actionTurnID}
	actionCorrelated := false
	for _, value := range actionFields {
		actionCorrelated = actionCorrelated || strings.TrimSpace(value) != ""
	}
	if actionCorrelated && (!validRequestID(run.actionRequestID) || !validDigest(run.actionRequestHash) || !validRecordID(run.actionTurnID)) {
		return fmt.Errorf("invalid Run action correlation")
	}
	if run.owner == nil || run.owner.ID() == "" || !validRecordID(run.id) || !validRecordID(run.lineageID) ||
		!validRecordID(run.contractRevisionID) || !validDigest(run.contractIdentity) ||
		!validRecordID(run.authorityGrantID) ||
		len(run.attemptIDs) == 0 || (run.sourceWorkspace != "" && (!filepath.IsAbs(run.sourceWorkspace) || filepath.Clean(run.sourceWorkspace) != run.sourceWorkspace)) ||
		!filepath.IsAbs(run.candidateWorkspaceRoot) ||
		filepath.Clean(run.candidateWorkspaceRoot) != run.candidateWorkspaceRoot ||
		run.createdAt.IsZero() || run.updatedAt.Before(run.createdAt) || run.version == 0 ||
		(run.version == 1) != (run.predecessorTag == "") || (run.predecessorTag != "" && !validDigest(run.predecessorTag)) {
		return fmt.Errorf("invalid run record")
	}
	for _, id := range append(append(append([]string(nil), run.attemptIDs...), run.checkpointIDs...), run.deliveryRecordIDs...) {
		if !validRecordID(id) {
			return fmt.Errorf("invalid linked record id %q", id)
		}
	}
	if run.acceptanceID != "" && !validRecordID(run.acceptanceID) {
		return fmt.Errorf("invalid latest Acceptance id")
	}
	switch run.status {
	case RunRunning:
		if run.blockReason != "" || run.terminalReason != "" {
			return fmt.Errorf("running run contains terminal state")
		}
	case RunBlocked:
		if strings.TrimSpace(run.blockReason) == "" || run.terminalReason != "" {
			return fmt.Errorf("blocked run requires a reason")
		}
	case RunCompleted:
		if !validRecordID(run.acceptanceID) || run.blockReason != "" || run.terminalReason != "" {
			return fmt.Errorf("completed run requires an acceptance id")
		}
	case RunFailed, RunCancelled:
		if strings.TrimSpace(run.terminalReason) == "" || run.blockReason != "" {
			return fmt.Errorf("terminal run requires a reason")
		}
	default:
		return fmt.Errorf("invalid run status %q", run.status)
	}
	return nil
}

func validateAttempt(attempt AttemptRecord) error {
	requestFields := []string{attempt.requestID, attempt.requestHash, attempt.turnID}
	requestCorrelated := false
	for _, value := range requestFields {
		requestCorrelated = requestCorrelated || strings.TrimSpace(value) != ""
	}
	if requestCorrelated && (!validRequestID(attempt.requestID) || !validDigest(attempt.requestHash) || !validRecordID(attempt.turnID)) {
		return fmt.Errorf("invalid Attempt request correlation")
	}
	if attempt.owner == nil || attempt.owner.ID() == "" || !validRecordID(attempt.id) ||
		!validRecordID(attempt.runLineageID) || attempt.sequence <= 0 ||
		attempt.id != fmt.Sprintf("attempt-%04d", attempt.sequence) || !validRecordID(attempt.runID) ||
		!validRecordID(attempt.contractRevisionID) || !validDigest(attempt.contractIdentity) ||
		!validRecordID(attempt.authorityGrantID) || attempt.startedAt.IsZero() || attempt.version == 0 ||
		(attempt.version == 1) != (attempt.predecessorTag == "") ||
		(attempt.predecessorTag != "" && !validDigest(attempt.predecessorTag)) {
		return fmt.Errorf("invalid attempt record")
	}
	switch attempt.status {
	case AttemptRunning:
		if attempt.finishedAt != nil || attempt.candidateID != "" || attempt.candidateHash != "" || attempt.failure != "" || attempt.interruption != "" {
			return fmt.Errorf("running attempt cannot have a finish time")
		}
	case AttemptInterrupted:
		if attempt.finishedAt == nil || attempt.finishedAt.Before(attempt.startedAt) ||
			strings.TrimSpace(attempt.interruption) == "" || attempt.failure != "" || attempt.candidateID != "" || attempt.candidateHash != "" {
			return fmt.Errorf("interrupted attempt requires a monotonic interruption reason")
		}
	case AttemptFailed:
		if attempt.finishedAt == nil || attempt.finishedAt.Before(attempt.startedAt) ||
			strings.TrimSpace(attempt.failure) == "" || attempt.interruption != "" || attempt.candidateID != "" || attempt.candidateHash != "" {
			return fmt.Errorf("failed attempt requires monotonic failure evidence")
		}
	case AttemptSucceeded:
		if attempt.finishedAt == nil || attempt.finishedAt.Before(attempt.startedAt) ||
			!validRecordID(attempt.candidateID) || !validDigest(attempt.candidateHash) || attempt.failure != "" || attempt.interruption != "" {
			return fmt.Errorf("succeeded attempt requires a monotonic finish time")
		}
	default:
		return fmt.Errorf("invalid attempt status %q", attempt.status)
	}
	return nil
}

func validDigest(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
