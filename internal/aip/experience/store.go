package experience

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

type Store struct{ Dir string }

func NewStore(dir string) Store { return Store{Dir: filepath.Clean(dir)} }

func (s Store) AppendEpisode(episode MemoryEpisode) (MemoryEpisode, error) {
	episode = episode.normalize()
	if episode.CreatedAt.IsZero() {
		episode.CreatedAt = time.Now().UTC()
	}
	if err := episode.Validate(); err != nil {
		return MemoryEpisode{}, err
	}
	hash, err := episode.provenance()
	if err != nil {
		return MemoryEpisode{}, err
	}
	episode.ProvenanceHash = hash
	if err := s.ensure(); err != nil {
		return MemoryEpisode{}, err
	}
	data, err := json.MarshalIndent(episode, "", "  ")
	if err != nil {
		return MemoryEpisode{}, err
	}
	path, err := s.episodePath(episode.ID)
	if err != nil {
		return MemoryEpisode{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return MemoryEpisode{}, fmt.Errorf("experience episode %q already exists", episode.ID)
		}
		return MemoryEpisode{}, err
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return MemoryEpisode{}, err
	}
	if err := f.Sync(); err != nil {
		return MemoryEpisode{}, err
	}
	return episode, nil
}

func (s Store) Episodes() ([]MemoryEpisode, error) {
	entries, err := os.ReadDir(filepath.Join(s.Dir, "episodes"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var episodes []MemoryEpisode
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Dir, "episodes", entry.Name()))
		if err != nil {
			return nil, err
		}
		var episode MemoryEpisode
		if err := json.Unmarshal(data, &episode); err != nil {
			return nil, err
		}
		episode = episode.normalize()
		if err := episode.Validate(); err != nil {
			return nil, err
		}
		hash, err := episode.provenance()
		if err != nil || hash != episode.ProvenanceHash {
			return nil, fmt.Errorf("experience episode %q provenance mismatch", episode.ID)
		}
		episodes = append(episodes, episode)
	}
	sort.Slice(episodes, func(i, j int) bool { return episodes[i].ID < episodes[j].ID })
	return episodes, nil
}

func (s Store) AppendInvalidation(invalidation Invalidation) (Invalidation, error) {
	invalidation.Version = firstNonEmpty(invalidation.Version, Version)
	invalidation.ID = strings.TrimSpace(invalidation.ID)
	invalidation.EpisodeID = strings.TrimSpace(invalidation.EpisodeID)
	invalidation.Reason = strings.TrimSpace(invalidation.Reason)
	invalidation.EvidenceIDs = normalizeStrings(invalidation.EvidenceIDs)
	if invalidation.ID == "" || invalidation.EpisodeID == "" || invalidation.Reason == "" || len(invalidation.EvidenceIDs) == 0 {
		return Invalidation{}, errors.New("invalidation requires id, episode id, reason and evidence")
	}
	if invalidation.CreatedAt.IsZero() {
		invalidation.CreatedAt = time.Now().UTC()
	}
	if !s.hasEpisode(invalidation.EpisodeID) {
		return Invalidation{}, fmt.Errorf("unknown experience episode %q", invalidation.EpisodeID)
	}
	if err := s.appendUnique("invalidations.jsonl", invalidation.ID, invalidation); err != nil {
		return Invalidation{}, err
	}
	return invalidation, nil
}

func (s Store) Invalidations() ([]Invalidation, error) {
	var values []Invalidation
	if err := s.readJSONL("invalidations.jsonl", &values); err != nil {
		return nil, err
	}
	return values, nil
}

func (s Store) RecordUse(receipt MemoryUseReceipt) (MemoryUseReceipt, error) {
	receipt.Version = firstNonEmpty(receipt.Version, Version)
	receipt.ID = strings.TrimSpace(receipt.ID)
	receipt.EpisodeID = strings.TrimSpace(receipt.EpisodeID)
	receipt.Reason = strings.TrimSpace(receipt.Reason)
	receipt.CurrentDifferences = normalizeStrings(receipt.CurrentDifferences)
	receipt.ProjectedActionIDs = normalizeStrings(receipt.ProjectedActionIDs)
	receipt.OutcomeEvidenceIDs = normalizeStrings(receipt.OutcomeEvidenceIDs)
	if receipt.ID == "" || receipt.EpisodeID == "" || receipt.Reason == "" || !validUseDecision(receipt.Decision) || !validHelpfulness(receipt.Helpfulness) {
		return MemoryUseReceipt{}, errors.New("memory use receipt requires id, episode id, decision, reason and helpfulness")
	}
	if receipt.Helpfulness != Unknown {
		assessed, err := AssessMemoryComparison(receipt.Comparison, receipt.EpisodeID)
		if err != nil {
			return MemoryUseReceipt{}, err
		}
		if assessed != receipt.Helpfulness {
			return MemoryUseReceipt{}, fmt.Errorf("memory helpfulness %q conflicts with paired evidence outcome %q", receipt.Helpfulness, assessed)
		}
	}
	if receipt.CreatedAt.IsZero() {
		receipt.CreatedAt = time.Now().UTC()
	}
	if !s.hasEpisode(receipt.EpisodeID) {
		return MemoryUseReceipt{}, fmt.Errorf("unknown experience episode %q", receipt.EpisodeID)
	}
	if err := s.appendUnique("uses.jsonl", receipt.ID, receipt); err != nil {
		return MemoryUseReceipt{}, err
	}
	return receipt, nil
}

func (s Store) UseReceipts() ([]MemoryUseReceipt, error) {
	var values []MemoryUseReceipt
	if err := s.readJSONL("uses.jsonl", &values); err != nil {
		return nil, err
	}
	return values, nil
}

func (s Store) Promote(request PromotionRequest) (PromotionDecision, error) {
	request.ID = strings.TrimSpace(request.ID)
	request.Summary = strings.TrimSpace(request.Summary)
	if request.Scope == "" {
		request.Scope = ScopeProject
	}
	request.EpisodeIDs = normalizeStrings(request.EpisodeIDs)
	if request.ID == "" || request.Summary == "" || !validPromotionKind(request.Kind) || (request.Scope != ScopeProject && request.Scope != ScopeGlobal) || len(request.EpisodeIDs) == 0 {
		return PromotionDecision{}, errors.New("promotion request is incomplete")
	}
	episodes, err := s.episodesByID(request.EpisodeIDs)
	if err != nil {
		return PromotionDecision{}, err
	}
	status, reason := promotionOutcome(request, episodes)
	decision := PromotionDecision{Version: Version, ID: request.ID, Kind: request.Kind, Scope: request.Scope, EpisodeIDs: request.EpisodeIDs, Summary: request.Summary, Status: status, Reason: reason, CreatedAt: time.Now().UTC()}
	if err := s.appendUnique("promotions.jsonl", decision.ID, decision); err != nil {
		return PromotionDecision{}, err
	}
	return decision, nil
}

func (s Store) Reconstruct(query MemoryQuery) (MemoryReview, error) {
	query.ProjectKey = strings.TrimSpace(query.ProjectKey)
	query.Goal = strings.TrimSpace(query.Goal)
	if query.ProjectKey == "" || query.Goal == "" || query.Current.TaskRevision == "" || query.Current.RepositoryHash == "" {
		return MemoryReview{}, errors.New("memory reconstruction requires project, goal and current source state")
	}
	episodes, err := s.Episodes()
	if err != nil {
		return MemoryReview{}, err
	}
	invalidations, err := s.Invalidations()
	if err != nil {
		return MemoryReview{}, err
	}
	byEpisode := map[string][]Invalidation{}
	for _, invalidation := range invalidations {
		byEpisode[invalidation.EpisodeID] = append(byEpisode[invalidation.EpisodeID], invalidation)
	}
	review := MemoryReview{Query: query}
	for _, episode := range episodes {
		if episode.ProjectKey != query.ProjectKey || relevance(query.Goal, episode) == 0 {
			continue
		}
		candidate := MemoryCandidate{Episode: episode, Invalidations: byEpisode[episode.ID]}
		candidate.Differences = sourceDifferences(episode, query.Current)
		switch {
		case len(candidate.Invalidations) > 0:
			candidate.SuggestedUse = UseReject
		case !episode.Outcome.HarnessVerified:
			candidate.SuggestedUse = UsePartial
		case len(candidate.Differences) == 0:
			candidate.SuggestedUse = UseAdopt
		default:
			candidate.SuggestedUse = UseAdapt
		}
		review.Candidates = append(review.Candidates, candidate)
	}
	sort.Slice(review.Candidates, func(i, j int) bool { return review.Candidates[i].Episode.ID < review.Candidates[j].Episode.ID })
	return review, nil
}

// ProjectContext turns a reconstructed review into the small, task-specific
// advisory view that may be shown to Builder. Rejected episodes stay out of
// the view; accepted facts and revisable attributions remain visibly distinct.
func ProjectContext(review MemoryReview, limit int) ContextProjection {
	if limit <= 0 {
		limit = 3
	}
	projection := ContextProjection{Version: Version}
	for _, candidate := range review.Candidates {
		if len(projection.Records) >= limit || candidate.SuggestedUse == UseReject {
			continue
		}
		projection.Records = append(projection.Records, ContextProjectionRecord{
			EpisodeID: candidate.Episode.ID, SuggestedUse: candidate.SuggestedUse,
			Differences:  append([]string(nil), candidate.Differences...),
			Facts:        append([]MemoryFact(nil), candidate.Episode.Facts...),
			Attributions: append([]Attribution(nil), candidate.Episode.Attributions...),
			Actions:      append([]Action(nil), candidate.Episode.Actions...),
		})
	}
	return projection
}

func (s Store) ensure() error {
	if strings.TrimSpace(s.Dir) == "" {
		return errors.New("experience store directory is required")
	}
	return os.MkdirAll(filepath.Join(s.Dir, "episodes"), 0o700)
}

func (s Store) episodePath(id string) (string, error) {
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, `/\\`) {
		return "", errors.New("invalid experience episode id")
	}
	return filepath.Join(s.Dir, "episodes", id+".json"), nil
}

func (s Store) hasEpisode(id string) bool {
	path, err := s.episodePath(id)
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

func (s Store) episodesByID(ids []string) ([]MemoryEpisode, error) {
	all, err := s.Episodes()
	if err != nil {
		return nil, err
	}
	byID := map[string]MemoryEpisode{}
	for _, episode := range all {
		byID[episode.ID] = episode
	}
	result := make([]MemoryEpisode, 0, len(ids))
	for _, id := range ids {
		episode, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown experience episode %q", id)
		}
		result = append(result, episode)
	}
	return result, nil
}

func (s Store) appendUnique(name, id string, value any) error {
	if err := s.ensure(); err != nil {
		return err
	}
	if err := s.containsID(name, id); err != nil {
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

func (s Store) containsID(name, id string) error {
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
			return fmt.Errorf("experience record %q already exists", id)
		}
	}
	return scanner.Err()
}

func (s Store) readJSONL(name string, target any) error {
	path := filepath.Join(s.Dir, name)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	var raw []json.RawMessage
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		raw = append(raw, append(json.RawMessage(nil), scanner.Bytes()...))
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, target)
}

func sourceDifferences(episode MemoryEpisode, current SourceState) []string {
	var differences []string
	if episode.TaskRevision != current.TaskRevision {
		differences = append(differences, "task_revision_changed")
	}
	if episode.RepositoryHash != current.RepositoryHash {
		differences = append(differences, "repository_hash_changed")
	}
	return differences
}

func relevance(goal string, episode MemoryEpisode) int {
	goalTerms := searchTerms(goal)
	text := strings.ToLower(strings.Join([]string{episode.Goal, strings.Join(episode.Applicability, " ")}, " "))
	count := 0
	for _, term := range goalTerms {
		if strings.Contains(text, term) {
			count++
		}
	}
	return count
}

// searchTerms preserves ordinary words and adds overlapping Han bigrams, so
// a Chinese task can recall related project experience without pretending a
// whitespace-only tokenizer understands Chinese.
func searchTerms(text string) []string {
	terms := map[string]bool{}
	for _, word := range strings.Fields(strings.ToLower(text)) {
		if len([]rune(word)) > 2 {
			terms[word] = true
		}
	}
	runes := []rune(strings.ToLower(text))
	for start := 0; start < len(runes); {
		if !unicode.Is(unicode.Han, runes[start]) {
			start++
			continue
		}
		end := start
		for end < len(runes) && unicode.Is(unicode.Han, runes[end]) {
			end++
		}
		for index := start; index+1 < end; index++ {
			terms[string(runes[index:index+2])] = true
		}
		if end-start == 1 {
			terms[string(runes[start:end])] = true
		}
		start = end
	}
	result := make([]string, 0, len(terms))
	for term := range terms {
		result = append(result, term)
	}
	sort.Strings(result)
	return result
}

func promotionOutcome(request PromotionRequest, episodes []MemoryEpisode) (PromotionStatus, string) {
	for _, episode := range episodes {
		if !episode.Outcome.HarnessVerified {
			return PromotionCandidate, "one or more episodes lack harness verification"
		}
	}
	if request.Scope == ScopeGlobal && !request.UserApproved {
		return PromotionCandidate, "global experience requires explicit user approval"
	}
	switch request.Kind {
	case PromotionProjectFact, PromotionUserDecision:
		return PromotionPromoted, "single harness-verified project fact or user decision"
	case PromotionProcedure, PromotionSkill, PromotionLoop, PromotionGraph:
		// AIP v1 keeps historical methods as an explicit-request-only archive.
		// A user may later ask to review or reuse one, but recorded experience
		// never becomes an automatically loaded project capability.
		return PromotionCandidate, "AIP v1 keeps historical methods as an explicit-request-only archive; it never promotes them into a project capability automatically"
	default:
		return PromotionCandidate, "unknown promotion kind remains an archive candidate"
	}
}

func validUseDecision(value UseDecision) bool {
	switch value {
	case UseAdopt, UseAdapt, UsePartial, UseCounterexample, UseReject:
		return true
	default:
		return false
	}
}

func validHelpfulness(value Helpfulness) bool {
	switch value {
	case Helped, Misled, Neutral, Unknown:
		return true
	default:
		return false
	}
}

func validPromotionKind(value PromotionKind) bool {
	switch value {
	case PromotionProjectFact, PromotionUserDecision, PromotionProcedure, PromotionSkill, PromotionLoop, PromotionGraph:
		return true
	default:
		return false
	}
}
