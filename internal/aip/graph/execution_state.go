package graph

import (
	"sort"
	"strings"
	"sync"
)

const ExecutionStateVersion = "aip.execution-state/v1"

type TargetLifecycleKind string

const (
	TargetExistingPreserve TargetLifecycleKind = "existing-preserve"
	TargetExistingModify   TargetLifecycleKind = "existing-modify"
	TargetExpectedCreate   TargetLifecycleKind = "expected-create"
	TargetExpectedDelete   TargetLifecycleKind = "expected-delete"
	TargetOptional         TargetLifecycleKind = "optional"
)

type TargetLifecycleStatus string

const (
	TargetExistingAtBaseline          TargetLifecycleStatus = "existing-at-baseline"
	TargetExpectedAbsentAtBaseline    TargetLifecycleStatus = "expected-absent-at-baseline"
	TargetCandidatePresent            TargetLifecycleStatus = "candidate-present"
	TargetCreationMissingAfterBuilder TargetLifecycleStatus = "creation-missing-after-builder"
	TargetCandidateDisappeared        TargetLifecycleStatus = "candidate-disappeared-between-attempts"
	TargetExistingRegression          TargetLifecycleStatus = "existing-regression"
	TargetEnvironmentUnavailable      TargetLifecycleStatus = "environment-unavailable"
	TargetVerificationUnavailable     TargetLifecycleStatus = "verification-unavailable"
)

// TargetLifecycle lets Harness state why an absent file matters. A planned
// new target is not an existing-regression merely because it is absent before
// Builder has had a chance to create it.
type TargetLifecycle struct {
	Path           string                `json:"path"`
	Kind           TargetLifecycleKind   `json:"kind"`
	BaselineStatus TargetLifecycleStatus `json:"baseline_status"`
	CurrentStatus  TargetLifecycleStatus `json:"current_status"`
	EvidenceIDs    []string              `json:"evidence_ids,omitempty"`
}

// CandidateCheckpoint is the Host-owned cumulative candidate used to restore
// an isolated workspace before a later repair attempt. CumulativePatch is
// deliberately excluded from JSON; the artifact is stored as a separate diff.
type CandidateCheckpoint struct {
	Version               string            `json:"version"`
	Attempt               int               `json:"attempt"`
	BaselineCommit        string            `json:"baseline_commit"`
	BaselineSnapshotHash  string            `json:"baseline_snapshot_hash"`
	CumulativePatchSHA256 string            `json:"cumulative_patch_sha256"`
	PatchArtifact         string            `json:"patch_artifact,omitempty"`
	ChangedPaths          []string          `json:"changed_paths"`
	TargetLifecycle       []TargetLifecycle `json:"target_lifecycle,omitempty"`
	VerificationStatus    string            `json:"verification_status"`
	CumulativePatch       []byte            `json:"-"`
}

func (c CandidateCheckpoint) Normalize() CandidateCheckpoint {
	c.Version = strings.TrimSpace(c.Version)
	c.BaselineCommit = strings.TrimSpace(c.BaselineCommit)
	c.BaselineSnapshotHash = strings.TrimSpace(c.BaselineSnapshotHash)
	c.CumulativePatchSHA256 = strings.TrimSpace(c.CumulativePatchSHA256)
	c.PatchArtifact = strings.TrimSpace(c.PatchArtifact)
	c.VerificationStatus = strings.TrimSpace(c.VerificationStatus)
	c.ChangedPaths = normalizedExecutionStrings(c.ChangedPaths)
	c.TargetLifecycle = append([]TargetLifecycle(nil), c.TargetLifecycle...)
	sort.Slice(c.TargetLifecycle, func(i, j int) bool { return c.TargetLifecycle[i].Path < c.TargetLifecycle[j].Path })
	c.CumulativePatch = append([]byte(nil), c.CumulativePatch...)
	return c
}

// CandidateCheckpointStore is shared across graph-scheduled activity calls.
// It prevents an L2 replan from silently discarding a previously valid patch.
type CandidateCheckpointStore struct {
	mu      sync.Mutex
	current *CandidateCheckpoint
}

func NewCandidateCheckpointStore() *CandidateCheckpointStore { return &CandidateCheckpointStore{} }

func NewCandidateCheckpointStoreFromSnapshot(value *CandidateCheckpoint) *CandidateCheckpointStore {
	store := NewCandidateCheckpointStore()
	if value != nil {
		store.Save(*value)
	}
	return store
}

func (s *CandidateCheckpointStore) Save(value CandidateCheckpoint) {
	if s == nil {
		return
	}
	value = value.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = &value
}

func (s *CandidateCheckpointStore) Current() (CandidateCheckpoint, bool) {
	if s == nil {
		return CandidateCheckpoint{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil {
		return CandidateCheckpoint{}, false
	}
	return s.current.Normalize(), true
}

func (s *CandidateCheckpointStore) Clear() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = nil
}

type BuilderAttemptReservation struct {
	Attempt int    `json:"attempt"`
	Reason  string `json:"reason"`
}

// BuilderAttemptLedger is monotonic and shared across retry, replan, research
// and ask-user branches. It tracks real Builder entries, not model proposals.
type BuilderAttemptLedger struct {
	mu           sync.Mutex
	Version      string                      `json:"version"`
	Limit        int                         `json:"limit"`
	Reservations []BuilderAttemptReservation `json:"reservations"`
}

// BuilderAttemptLedgerSnapshot is the immutable, serializable view exposed in
// receipts and execution results. The live ledger deliberately stays Host-only
// because it carries synchronization state and is the authority that reserves
// the next Builder attempt.
type BuilderAttemptLedgerSnapshot struct {
	Version      string                      `json:"version"`
	Limit        int                         `json:"limit"`
	Reservations []BuilderAttemptReservation `json:"reservations"`
}

func NewBuilderAttemptLedger(limit int) *BuilderAttemptLedger {
	return &BuilderAttemptLedger{Version: ExecutionStateVersion, Limit: limit}
}

func NewBuilderAttemptLedgerFromSnapshot(snapshot BuilderAttemptLedgerSnapshot) *BuilderAttemptLedger {
	version := strings.TrimSpace(snapshot.Version)
	if version == "" {
		version = ExecutionStateVersion
	}
	return &BuilderAttemptLedger{
		Version:      version,
		Limit:        snapshot.Limit,
		Reservations: append([]BuilderAttemptReservation(nil), snapshot.Reservations...),
	}
}

func (l *BuilderAttemptLedger) Reserve(reason string) (BuilderAttemptReservation, bool) {
	if l == nil {
		return BuilderAttemptReservation{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Limit <= 0 || len(l.Reservations) >= l.Limit {
		return BuilderAttemptReservation{}, false
	}
	reservation := BuilderAttemptReservation{Attempt: len(l.Reservations) + 1, Reason: strings.TrimSpace(reason)}
	l.Reservations = append(l.Reservations, reservation)
	return reservation, true
}

func (l *BuilderAttemptLedger) Remaining() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(0, l.Limit-len(l.Reservations))
}

func (l *BuilderAttemptLedger) Snapshot() BuilderAttemptLedgerSnapshot {
	if l == nil {
		return BuilderAttemptLedgerSnapshot{Version: ExecutionStateVersion}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return BuilderAttemptLedgerSnapshot{Version: l.Version, Limit: l.Limit, Reservations: append([]BuilderAttemptReservation(nil), l.Reservations...)}
}

func normalizedExecutionStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			seen[value] = true
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
