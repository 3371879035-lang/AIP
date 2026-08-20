package feedback

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Store struct{ Dir string }

var mutationMu sync.Mutex

func NewStore(dir string) Store { return Store{Dir: filepath.Clean(dir)} }

func (s Store) AppendOffer(value PendingFeedbackOffer) (PendingFeedbackOffer, error) {
	if value.ID == "" {
		return value, fmt.Errorf("feedback offer requires id")
	}
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	value.SourceRequirements = normalizeStrings(value.SourceRequirements)
	value.SourceNonGoals = normalizeStrings(value.SourceNonGoals)
	return value, s.append("offers.jsonl", value.ID, value)
}

func (s Store) AppendEpisode(value FeedbackEpisode) (FeedbackEpisode, error) {
	value.RawText = strings.TrimSpace(value.RawText)
	value.EvidenceIDs = normalizeStrings(value.EvidenceIDs)
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if err := value.Validate(); err != nil {
		return FeedbackEpisode{}, err
	}
	copy := value
	copy.ContentHash = ""
	data, err := json.Marshal(copy)
	if err != nil {
		return FeedbackEpisode{}, err
	}
	hash := sha256.Sum256(data)
	value.ContentHash = hex.EncodeToString(hash[:])
	return value, s.append("episodes.jsonl", value.ID, value)
}

func (s Store) AppendRouting(value FeedbackRoutingDecision) (FeedbackRoutingDecision, error) {
	value.Kinds = normalizeKinds(value.Kinds)
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if value.ID == "" || value.EpisodeID == "" || len(value.Kinds) == 0 || strings.TrimSpace(value.Reason) == "" {
		return value, fmt.Errorf("feedback routing decision is incomplete")
	}
	return value, s.append("routing.jsonl", value.ID, value)
}

// AppendRevisionCandidate is intentionally inert. It records the user's
// request to revisit a delivery without changing the existing FrozenTask,
// AcceptanceRevision, scope, or technical success state.
func (s Store) AppendRevisionCandidate(value RevisionCandidate) (RevisionCandidate, error) {
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if value.State == "" {
		value.State = "needs_l1_confirmation"
	}
	value.SourceRequirements = normalizeStrings(value.SourceRequirements)
	value.SourceNonGoals = normalizeStrings(value.SourceNonGoals)
	if err := value.Validate(); err != nil {
		return RevisionCandidate{}, err
	}
	return value, s.append("revision-candidates.jsonl", value.ID, value)
}

func (s Store) AppendRevisionResolution(value RevisionResolution) (RevisionResolution, error) {
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if err := value.Validate(); err != nil {
		return RevisionResolution{}, err
	}
	return value, s.append("revision-resolutions.jsonl", value.ID, value)
}

func (s Store) AppendPreference(value PreferenceCandidate) (PreferenceCandidate, error) {
	value.EpisodeIDs = normalizeStrings(value.EpisodeIDs)
	value.Applicability = normalizeStrings(value.Applicability)
	value.Exclusions = normalizeStrings(value.Exclusions)
	value.Supersedes = normalizeStrings(value.Supersedes)
	if value.State == "" {
		value.State = CandidateTentative
	}
	if value.Kind == "" {
		value.Kind = PreferenceDelivery
	}
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if err := value.Validate(); err != nil {
		return value, err
	}
	return value, s.append("preferences.jsonl", value.ID, value)
}

func (s Store) RecordPreferenceUse(value PreferenceUseReceipt) (PreferenceUseReceipt, error) {
	value.EvidenceIDs = normalizeStrings(value.EvidenceIDs)
	if value.Outcome == "" {
		value.Outcome = UseUnknown
	}
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if value.ID == "" || value.CandidateID == "" || value.TaskHash == "" || value.RevisionHash == "" || value.Decision == "" || value.ContextHash == "" {
		return value, fmt.Errorf("preference use receipt is incomplete")
	}
	return value, s.append("uses.jsonl", value.ID, value)
}

func (s Store) AppendPromotion(value PreferencePromotionDecision) (PreferencePromotionDecision, error) {
	value.EvidenceIDs = normalizeStrings(value.EvidenceIDs)
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if value.ID == "" || value.CandidateID == "" || value.Status == "" || value.Reason == "" {
		return value, fmt.Errorf("preference promotion decision is incomplete")
	}
	return value, s.append("promotions.jsonl", value.ID, value)
}

// EnqueueOptimization only records a request. It never starts a model call,
// changes a Skill/Prompt/Graph, or spends a budget.
func (s Store) EnqueueOptimization(value OptimizationRequest) (OptimizationRequest, error) {
	value.EpisodeIDs = normalizeStrings(value.EpisodeIDs)
	value.TaskHashes = normalizeStrings(value.TaskHashes)
	if value.CreatedAt.IsZero() {
		value.CreatedAt = time.Now().UTC()
	}
	if value.ID == "" || value.Classification == "" || value.Summary == "" {
		return value, fmt.Errorf("optimization request is incomplete")
	}
	if len(value.EpisodeIDs) < 3 || len(value.TaskHashes) < 2 {
		return value, fmt.Errorf("optimization requires three episodes across two tasks")
	}
	return value, s.append("optimization.jsonl", value.ID, value)
}

func (s Store) Preferences() ([]PreferenceCandidate, error) {
	var values []PreferenceCandidate
	return values, s.read("preferences.jsonl", &values)
}

// PreferenceUses returns every append-only use and later outcome assessment.
// Callers must preserve earlier receipts rather than overwriting an unknown
// result with a later user response.
func (s Store) PreferenceUses() ([]PreferenceUseReceipt, error) {
	var values []PreferenceUseReceipt
	return values, s.read("uses.jsonl", &values)
}

// EffectivePreferences applies the append-only promotion history to preference
// candidates. Rejected, superseded and archived records remain on disk for
// audit, but are never returned to ContextArbiter as active user guidance.
func (s Store) EffectivePreferences() ([]PreferenceCandidate, error) {
	values, err := s.Preferences()
	if err != nil {
		return nil, err
	}
	var promotions []PreferencePromotionDecision
	if err := s.read("promotions.jsonl", &promotions); err != nil {
		return nil, err
	}
	latest := map[string]PreferencePromotionDecision{}
	for _, promotion := range promotions {
		previous, ok := latest[promotion.CandidateID]
		if !ok || previous.CreatedAt.Before(promotion.CreatedAt) || (previous.CreatedAt.Equal(promotion.CreatedAt) && previous.ID < promotion.ID) {
			latest[promotion.CandidateID] = promotion
		}
	}
	active := make([]PreferenceCandidate, 0, len(values))
	for _, value := range values {
		if promotion, ok := latest[value.ID]; ok {
			switch promotion.Status {
			case PromotionConfirmed:
				value.State = CandidateConfirmed
			case PromotionRejected:
				value.State = CandidateRejected
			case PromotionReplaced:
				value.State = CandidateSuperseded
			case PromotionArchived:
				value.State = CandidateArchived
			}
		}
		if value.State == CandidateTentative || value.State == CandidateConfirmed {
			active = append(active, value)
		}
	}
	return active, nil
}

func (s Store) Offers() ([]PendingFeedbackOffer, error) {
	var values []PendingFeedbackOffer
	return values, s.read("offers.jsonl", &values)
}

// PendingOffer returns the latest offer which has not yet received a feedback
// episode. A user beginning another task does not count as satisfaction and
// therefore does not consume the offer.
func (s Store) PendingOffer() (PendingFeedbackOffer, bool, error) {
	offers, err := s.Offers()
	if err != nil {
		return PendingFeedbackOffer{}, false, err
	}
	episodes, err := s.Episodes()
	if err != nil {
		return PendingFeedbackOffer{}, false, err
	}
	consumed := map[string]bool{}
	for _, episode := range episodes {
		if episode.OfferID != "" {
			consumed[episode.OfferID] = true
		}
	}
	for index := len(offers) - 1; index >= 0; index-- {
		if !consumed[offers[index].ID] {
			return offers[index], true, nil
		}
	}
	return PendingFeedbackOffer{}, false, nil
}
func (s Store) Episodes() ([]FeedbackEpisode, error) {
	var values []FeedbackEpisode
	return values, s.read("episodes.jsonl", &values)
}

func (s Store) RevisionCandidates() ([]RevisionCandidate, error) {
	var values []RevisionCandidate
	return values, s.read("revision-candidates.jsonl", &values)
}

// PendingRevisionCandidate returns the newest correction request that still
// needs an explicit user confirmation. A later confirmation is append-only and
// consumes the candidate without changing the original task revision.
func (s Store) PendingRevisionCandidate() (RevisionCandidate, bool, error) {
	candidates, err := s.RevisionCandidates()
	if err != nil {
		return RevisionCandidate{}, false, err
	}
	var resolutions []RevisionResolution
	if err := s.read("revision-resolutions.jsonl", &resolutions); err != nil {
		return RevisionCandidate{}, false, err
	}
	resolved := make(map[string]bool, len(resolutions))
	for _, resolution := range resolutions {
		if resolution.Decision == "confirmed" || resolution.Decision == "rejected" {
			resolved[resolution.CandidateID] = true
		}
	}
	for index := len(candidates) - 1; index >= 0; index-- {
		candidate := candidates[index]
		if candidate.State == "needs_l1_confirmation" && !resolved[candidate.ID] {
			return candidate, true, nil
		}
	}
	return RevisionCandidate{}, false, nil
}

func (s Store) append(name, id string, value any) error {
	if strings.TrimSpace(s.Dir) == "" {
		return fmt.Errorf("feedback store directory is required")
	}
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if err := s.ensureAbsent(name, id); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (s Store) ensureAbsent(name, id string) error {
	path := filepath.Join(s.Dir, name)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var item struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return err
		}
		if item.ID == id {
			return fmt.Errorf("feedback record %q already exists", id)
		}
	}
	return scanner.Err()
}

func (s Store) read(name string, target any) error {
	data, err := os.ReadFile(filepath.Join(s.Dir, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	lines := make([]json.RawMessage, 0)
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		lines = append(lines, append(json.RawMessage(nil), scanner.Bytes()...))
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	data, err = json.Marshal(lines)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func normalizeKinds(values []RoutingKind) []RoutingKind {
	seen := map[RoutingKind]bool{}
	result := []RoutingKind{}
	for _, value := range values {
		if value != RouteCurrentTask && value != RoutePreference && value != RouteOptimization {
			continue
		}
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
