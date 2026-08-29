package graph

import "strings"

type FailureRecord struct {
	Attempt            int      `json:"attempt"`
	StopReason         string   `json:"stop_reason"`
	FailureFingerprint string   `json:"failure_fingerprint,omitempty"`
	MethodFingerprint  string   `json:"method_fingerprint,omitempty"`
	CandidateHash      string   `json:"candidate_hash,omitempty"`
	EvidenceHash       string   `json:"evidence_hash,omitempty"`
	EvidenceIDs        []string `json:"evidence_ids,omitempty"`
	CanonicalDiff      string   `json:"canonical_diff,omitempty"`
	DiffTruncated      bool     `json:"diff_truncated,omitempty"`
}

func (r FailureRecord) Normalize() FailureRecord {
	r.StopReason = strings.TrimSpace(r.StopReason)
	r.FailureFingerprint = strings.TrimSpace(r.FailureFingerprint)
	r.MethodFingerprint = strings.TrimSpace(r.MethodFingerprint)
	r.CandidateHash = strings.TrimSpace(r.CandidateHash)
	r.EvidenceHash = strings.TrimSpace(r.EvidenceHash)
	r.EvidenceIDs = normalizedExecutionStrings(r.EvidenceIDs)
	return r
}

type MethodDelta struct {
	PreviousFingerprint string   `json:"previous_fingerprint,omitempty"`
	CurrentFingerprint  string   `json:"current_fingerprint"`
	ChangedAssumptions  []string `json:"changed_assumptions,omitempty"`
	ChangedActions      []string `json:"changed_actions,omitempty"`
	EvidenceIDs         []string `json:"evidence_ids,omitempty"`
}

func (d MethodDelta) Substantial() bool {
	return strings.TrimSpace(d.CurrentFingerprint) != "" &&
		(strings.TrimSpace(d.PreviousFingerprint) != strings.TrimSpace(d.CurrentFingerprint) || len(d.ChangedAssumptions) > 0 || len(d.ChangedActions) > 0)
}

type RecoveryProposal struct {
	Action          string      `json:"action"`
	PreviousFailure string      `json:"previous_failure"`
	Delta           MethodDelta `json:"method_delta"`
	EvidenceIDs     []string    `json:"evidence_ids"`
}

type DiscriminatingEvidenceRequest struct {
	Question              string   `json:"question"`
	CompetingExplanations []string `json:"competing_explanations"`
	AllowedInspection     string   `json:"allowed_inspection"`
	EvidenceIDs           []string `json:"evidence_ids"`
}
