// Package experience stores evidence-backed AIP experience separately from
// Reasonix's general-purpose fact memory. Episodes are immutable so later
// reflection can revise an interpretation without rewriting what happened.
package experience

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
)

const Version = "aip.experience/v1"

type MemoryFact struct {
	ID          string   `json:"id"`
	Statement   string   `json:"statement"`
	EvidenceIDs []string `json:"evidence_ids"`
}

// Attribution is an explanation proposed during a run. It is deliberately
// distinct from MemoryFact because explanations can later be disproved.
type Attribution struct {
	ID          string   `json:"id"`
	Statement   string   `json:"statement"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type Action struct {
	ID          string   `json:"id"`
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidence_ids"`
}

type Outcome struct {
	Summary         string   `json:"summary"`
	HarnessVerified bool     `json:"harness_verified"`
	EvidenceIDs     []string `json:"evidence_ids"`
}

type MemoryEpisode struct {
	Version        string        `json:"version"`
	ID             string        `json:"id"`
	ProjectKey     string        `json:"project_key"`
	TaskRevision   string        `json:"task_revision"`
	RepositoryHash string        `json:"repository_hash"`
	Goal           string        `json:"goal"`
	Facts          []MemoryFact  `json:"facts"`
	Attributions   []Attribution `json:"attributions"`
	Actions        []Action      `json:"actions"`
	Outcome        Outcome       `json:"outcome"`
	Applicability  []string      `json:"applicability"`
	CreatedAt      time.Time     `json:"created_at"`
	ProvenanceHash string        `json:"provenance_hash"`
}

type SourceState struct {
	TaskRevision   string `json:"task_revision"`
	RepositoryHash string `json:"repository_hash"`
}

type UseDecision string

const (
	UseAdopt          UseDecision = "adopt"
	UseAdapt          UseDecision = "adapt"
	UsePartial        UseDecision = "partial"
	UseCounterexample UseDecision = "counterexample"
	UseReject         UseDecision = "reject"
)

type MemoryQuery struct {
	ProjectKey string      `json:"project_key"`
	Goal       string      `json:"goal"`
	Current    SourceState `json:"current"`
}

type MemoryCandidate struct {
	Episode       MemoryEpisode  `json:"episode"`
	Differences   []string       `json:"differences"`
	SuggestedUse  UseDecision    `json:"suggested_use"`
	Invalidations []Invalidation `json:"invalidations,omitempty"`
}

type MemoryReview struct {
	Query      MemoryQuery       `json:"query"`
	Candidates []MemoryCandidate `json:"candidates"`
}

// ContextProjection is the only history Builder may receive. It is advisory,
// never the authoritative FrozenTask, scope, or acceptance contract. Raw role
// transcripts and hidden validation are excluded by type.
type ContextProjection struct {
	Version string                    `json:"version"`
	Records []ContextProjectionRecord `json:"records,omitempty"`
}

type ContextProjectionRecord struct {
	EpisodeID    string        `json:"episode_id"`
	SuggestedUse UseDecision   `json:"suggested_use"`
	Differences  []string      `json:"differences,omitempty"`
	Facts        []MemoryFact  `json:"facts"`
	Attributions []Attribution `json:"attributions,omitempty"`
	Actions      []Action      `json:"actions,omitempty"`
}

type Invalidation struct {
	Version     string    `json:"version"`
	ID          string    `json:"id"`
	EpisodeID   string    `json:"episode_id"`
	Reason      string    `json:"reason"`
	EvidenceIDs []string  `json:"evidence_ids"`
	CreatedAt   time.Time `json:"created_at"`
}

type Helpfulness string

const (
	Helped  Helpfulness = "helped"
	Misled  Helpfulness = "misled"
	Neutral Helpfulness = "neutral"
	Unknown Helpfulness = "unknown"
)

type MemoryUseReceipt struct {
	Version            string                    `json:"version"`
	ID                 string                    `json:"id"`
	EpisodeID          string                    `json:"episode_id"`
	Decision           UseDecision               `json:"decision"`
	Reason             string                    `json:"reason"`
	CurrentDifferences []string                  `json:"current_differences,omitempty"`
	ProjectedActionIDs []string                  `json:"projected_action_ids,omitempty"`
	OutcomeEvidenceIDs []string                  `json:"outcome_evidence_ids,omitempty"`
	Helpfulness        Helpfulness               `json:"helpfulness"`
	Comparison         *MemoryComparisonEvidence `json:"comparison,omitempty"`
	CreatedAt          time.Time                 `json:"created_at"`
}

// PairedRunEvidence is the minimum mechanical identity and outcome required
// to compare a no-memory baseline with a memory treatment. It deliberately
// excludes model explanations: only Host-owned run identities and Harness
// outcomes may support a helpfulness claim.
type PairedRunEvidence struct {
	TaskHash          string   `json:"task_hash"`
	RevisionHash      string   `json:"revision_hash"`
	RepositoryHash    string   `json:"repository_hash"`
	ExecutionHash     string   `json:"execution_hash"`
	ModelIdentityHash string   `json:"model_identity_hash"`
	MemoryEpisodeIDs  []string `json:"memory_episode_ids,omitempty"`
	HarnessVerified   bool     `json:"harness_verified"`
	Attempts          int      `json:"attempts"`
	EvidenceIDs       []string `json:"evidence_ids"`
}

type MemoryComparisonEvidence struct {
	Baseline  PairedRunEvidence `json:"baseline"`
	Treatment PairedRunEvidence `json:"treatment"`
}

func AssessMemoryComparison(comparison *MemoryComparisonEvidence, episodeID string) (Helpfulness, error) {
	if comparison == nil {
		return Unknown, errors.New("memory helpfulness requires paired evidence")
	}
	episodeID = strings.TrimSpace(episodeID)
	baseline := normalizePairedRun(comparison.Baseline)
	treatment := normalizePairedRun(comparison.Treatment)
	if episodeID == "" || !validPairedRun(baseline) || !validPairedRun(treatment) {
		return Unknown, errors.New("memory comparison evidence is incomplete")
	}
	if baseline.TaskHash != treatment.TaskHash || baseline.RevisionHash != treatment.RevisionHash ||
		baseline.RepositoryHash != treatment.RepositoryHash || baseline.ExecutionHash != treatment.ExecutionHash ||
		baseline.ModelIdentityHash != treatment.ModelIdentityHash {
		return Unknown, errors.New("memory comparison runs are not mechanically comparable")
	}
	if !comparisonDiffersOnlyByEpisode(baseline.MemoryEpisodeIDs, treatment.MemoryEpisodeIDs, episodeID) {
		return Unknown, errors.New("memory comparison did not isolate the claimed episode")
	}
	switch {
	case !baseline.HarnessVerified && treatment.HarnessVerified:
		return Helped, nil
	case baseline.HarnessVerified && !treatment.HarnessVerified:
		return Misled, nil
	default:
		return Neutral, nil
	}
}

func normalizePairedRun(run PairedRunEvidence) PairedRunEvidence {
	run.TaskHash = strings.TrimSpace(run.TaskHash)
	run.RevisionHash = strings.TrimSpace(run.RevisionHash)
	run.RepositoryHash = strings.TrimSpace(run.RepositoryHash)
	run.ExecutionHash = strings.TrimSpace(run.ExecutionHash)
	run.ModelIdentityHash = strings.TrimSpace(run.ModelIdentityHash)
	run.MemoryEpisodeIDs = normalizeStrings(run.MemoryEpisodeIDs)
	run.EvidenceIDs = normalizeStrings(run.EvidenceIDs)
	return run
}

func validPairedRun(run PairedRunEvidence) bool {
	return run.TaskHash != "" && run.RevisionHash != "" && run.RepositoryHash != "" &&
		run.ExecutionHash != "" && run.ModelIdentityHash != "" && run.Attempts > 0 && len(run.EvidenceIDs) > 0
}

func comparisonDiffersOnlyByEpisode(baseline, treatment []string, episodeID string) bool {
	want := append(append([]string(nil), baseline...), episodeID)
	want = normalizeStrings(want)
	treatment = normalizeStrings(treatment)
	if len(want) != len(treatment) {
		return false
	}
	for index := range want {
		if want[index] != treatment[index] {
			return false
		}
	}
	return true
}

type PromotionKind string

const (
	PromotionProjectFact  PromotionKind = "project_fact"
	PromotionUserDecision PromotionKind = "user_decision"
	PromotionProcedure    PromotionKind = "procedure"
	PromotionSkill        PromotionKind = "skill"
	PromotionLoop         PromotionKind = "loop"
	PromotionGraph        PromotionKind = "graph"
)

type PromotionScope string

const (
	ScopeProject PromotionScope = "project"
	ScopeGlobal  PromotionScope = "global"
)

type PromotionStatus string

const (
	PromotionCandidate PromotionStatus = "candidate"
	PromotionPromoted  PromotionStatus = "promoted"
	PromotionRevoked   PromotionStatus = "revoked"
)

type PromotionRequest struct {
	ID           string         `json:"id"`
	Kind         PromotionKind  `json:"kind"`
	Scope        PromotionScope `json:"scope"`
	EpisodeIDs   []string       `json:"episode_ids"`
	Summary      string         `json:"summary"`
	UserApproved bool           `json:"user_approved"`
}

type PromotionDecision struct {
	Version    string          `json:"version"`
	ID         string          `json:"id"`
	Kind       PromotionKind   `json:"kind"`
	Scope      PromotionScope  `json:"scope"`
	EpisodeIDs []string        `json:"episode_ids"`
	Summary    string          `json:"summary"`
	Status     PromotionStatus `json:"status"`
	Reason     string          `json:"reason"`
	CreatedAt  time.Time       `json:"created_at"`
}

func (e MemoryEpisode) normalize() MemoryEpisode {
	e.Version = firstNonEmpty(e.Version, Version)
	e.ID = strings.TrimSpace(e.ID)
	e.ProjectKey = strings.TrimSpace(e.ProjectKey)
	e.TaskRevision = strings.TrimSpace(e.TaskRevision)
	e.RepositoryHash = strings.TrimSpace(e.RepositoryHash)
	e.Goal = strings.TrimSpace(e.Goal)
	e.Applicability = normalizeStrings(e.Applicability)
	for i := range e.Facts {
		e.Facts[i].ID = strings.TrimSpace(e.Facts[i].ID)
		e.Facts[i].Statement = strings.TrimSpace(e.Facts[i].Statement)
		e.Facts[i].EvidenceIDs = normalizeStrings(e.Facts[i].EvidenceIDs)
	}
	for i := range e.Attributions {
		e.Attributions[i].ID = strings.TrimSpace(e.Attributions[i].ID)
		e.Attributions[i].Statement = strings.TrimSpace(e.Attributions[i].Statement)
		e.Attributions[i].EvidenceIDs = normalizeStrings(e.Attributions[i].EvidenceIDs)
	}
	for i := range e.Actions {
		e.Actions[i].ID = strings.TrimSpace(e.Actions[i].ID)
		e.Actions[i].Summary = strings.TrimSpace(e.Actions[i].Summary)
		e.Actions[i].EvidenceIDs = normalizeStrings(e.Actions[i].EvidenceIDs)
	}
	e.Outcome.Summary = strings.TrimSpace(e.Outcome.Summary)
	e.Outcome.EvidenceIDs = normalizeStrings(e.Outcome.EvidenceIDs)
	sort.Slice(e.Facts, func(i, j int) bool { return e.Facts[i].ID < e.Facts[j].ID })
	sort.Slice(e.Attributions, func(i, j int) bool { return e.Attributions[i].ID < e.Attributions[j].ID })
	sort.Slice(e.Actions, func(i, j int) bool { return e.Actions[i].ID < e.Actions[j].ID })
	return e
}

func (e MemoryEpisode) Validate() error {
	if e.ID == "" || e.ProjectKey == "" || e.TaskRevision == "" || e.RepositoryHash == "" || e.Goal == "" {
		return errors.New("experience episode requires id, project key, task revision, repository hash and goal")
	}
	if len(e.Facts) == 0 || len(e.Outcome.EvidenceIDs) == 0 {
		return errors.New("experience episode requires facts and outcome evidence")
	}
	for _, fact := range e.Facts {
		if fact.ID == "" || fact.Statement == "" || len(fact.EvidenceIDs) == 0 {
			return errors.New("experience fact requires id, statement and evidence")
		}
	}
	for _, attribution := range e.Attributions {
		if attribution.ID == "" || attribution.Statement == "" || len(attribution.EvidenceIDs) == 0 {
			return errors.New("experience attribution requires id, statement and evidence")
		}
	}
	return nil
}

func (e MemoryEpisode) provenance() (string, error) {
	copy := e
	copy.ProvenanceHash = ""
	b, err := json.Marshal(copy)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

func normalizeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

func firstNonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}
