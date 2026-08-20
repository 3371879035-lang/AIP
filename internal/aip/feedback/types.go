// Package feedback owns AIP's typed, append-only user-feedback records.
// Reasonix memory may display confirmed projections, but these records remain
// the authority for routing, scope, provenance and promotion decisions.
package feedback

import (
	"errors"
	"sort"
	"strings"
	"time"
)

const Version = "aip-feedback-v1"

type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

type UserOutcome string

const (
	OutcomeSatisfied   UserOutcome = "satisfied"
	OutcomePartial     UserOutcome = "partial"
	OutcomeUnsatisfied UserOutcome = "unsatisfied"
	OutcomeSkipped     UserOutcome = "skipped"
	OutcomeUnknown     UserOutcome = "unknown"
)

type RoutingKind string

const (
	RouteCurrentTask  RoutingKind = "current_task"
	RoutePreference   RoutingKind = "preference"
	RouteOptimization RoutingKind = "optimization"
)

type CandidateState string

const (
	CandidateTentative  CandidateState = "tentative"
	CandidateConfirmed  CandidateState = "confirmed"
	CandidateRejected   CandidateState = "rejected"
	CandidateSuperseded CandidateState = "superseded"
	CandidateArchived   CandidateState = "archived"
)

// PreferenceKind keeps harmless interaction preferences away from technical
// execution. Existing records with an empty kind are treated as delivery
// preferences, which is intentionally the least-privileged interpretation.
type PreferenceKind string

const (
	PreferenceDelivery PreferenceKind = "delivery"
	PreferenceWorkflow PreferenceKind = "workflow"
)

type UseOutcome string

const (
	UseUnknown  UseOutcome = "unknown"
	UseHelped   UseOutcome = "helped"
	UseRejected UseOutcome = "rejected"
)

// PendingFeedbackOffer is non-blocking: ready remains a Harness decision.
type PendingFeedbackOffer struct {
	ID                 string    `json:"id"`
	TaskHash           string    `json:"task_hash"`
	RevisionHash       string    `json:"revision_hash"`
	DeliveryID         string    `json:"delivery_id"`
	SourceGoal         string    `json:"source_goal,omitempty"`
	SourceRequirements []string  `json:"source_requirements,omitempty"`
	SourceNonGoals     []string  `json:"source_non_goals,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
}

type FeedbackEpisode struct {
	ID           string      `json:"id"`
	OfferID      string      `json:"offer_id,omitempty"`
	TaskHash     string      `json:"task_hash"`
	RevisionHash string      `json:"revision_hash"`
	DeliveryID   string      `json:"delivery_id,omitempty"`
	RawText      string      `json:"raw_text,omitempty"`
	Source       string      `json:"source"`
	UserOutcome  UserOutcome `json:"user_outcome"`
	EvidenceIDs  []string    `json:"evidence_ids"`
	CreatedAt    time.Time   `json:"created_at"`
	ContentHash  string      `json:"content_hash"`
}

// FeedbackRoutingDecision contains the model/L1 interpretation separately
// from FeedbackEpisode.RawText. A mixed response may use several routes.
type FeedbackRoutingDecision struct {
	ID        string        `json:"id"`
	EpisodeID string        `json:"episode_id"`
	Kinds     []RoutingKind `json:"kinds"`
	Reason    string        `json:"reason"`
	CreatedAt time.Time     `json:"created_at"`
}

// RevisionCandidate preserves an explicit request to revisit a delivered task
// without pretending that raw user feedback is already a SpecDelta. Only a
// later L1/user confirmation may create a new FrozenTask revision.
type RevisionCandidate struct {
	ID                 string    `json:"id"`
	EpisodeID          string    `json:"episode_id"`
	TaskHash           string    `json:"task_hash"`
	RevisionHash       string    `json:"revision_hash"`
	DeliveryID         string    `json:"delivery_id,omitempty"`
	SourceGoal         string    `json:"source_goal,omitempty"`
	SourceRequirements []string  `json:"source_requirements,omitempty"`
	SourceNonGoals     []string  `json:"source_non_goals,omitempty"`
	FeedbackText       string    `json:"feedback_text,omitempty"`
	State              string    `json:"state"`
	CreatedAt          time.Time `json:"created_at"`
}

// RevisionResolution records an explicit user decision to start or reject a
// new task revision. It never mutates the prior FrozenTask or its evidence.
type RevisionResolution struct {
	ID          string    `json:"id"`
	CandidateID string    `json:"candidate_id"`
	Decision    string    `json:"decision"`
	RunID       string    `json:"run_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type PreferenceCandidate struct {
	ID             string         `json:"id"`
	EpisodeIDs     []string       `json:"episode_ids"`
	Statement      string         `json:"statement"`
	Kind           PreferenceKind `json:"kind,omitempty"`
	Applicability  []string       `json:"applicability,omitempty"`
	Exclusions     []string       `json:"exclusions,omitempty"`
	Scope          Scope          `json:"scope"`
	ExplicitGlobal bool           `json:"explicit_global,omitempty"`
	State          CandidateState `json:"state"`
	Supersedes     []string       `json:"supersedes,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

func (c PreferenceCandidate) EffectiveKind() PreferenceKind {
	if c.Kind == PreferenceWorkflow {
		return PreferenceWorkflow
	}
	return PreferenceDelivery
}

type PreferenceUseReceipt struct {
	ID           string     `json:"id"`
	CandidateID  string     `json:"candidate_id"`
	TaskHash     string     `json:"task_hash"`
	RevisionHash string     `json:"revision_hash"`
	Decision     string     `json:"decision"`
	ContextHash  string     `json:"context_hash"`
	Outcome      UseOutcome `json:"outcome"`
	EvidenceIDs  []string   `json:"evidence_ids"`
	CreatedAt    time.Time  `json:"created_at"`
}

type PromotionStatus string

const (
	PromotionConfirmed PromotionStatus = "confirmed"
	PromotionHold      PromotionStatus = "hold"
	PromotionRejected  PromotionStatus = "rejected"
	PromotionReplaced  PromotionStatus = "replaced"
	PromotionArchived  PromotionStatus = "archived"
)

type PreferencePromotionDecision struct {
	ID          string          `json:"id"`
	CandidateID string          `json:"candidate_id"`
	Status      PromotionStatus `json:"status"`
	Reason      string          `json:"reason"`
	EvidenceIDs []string        `json:"evidence_ids"`
	CreatedAt   time.Time       `json:"created_at"`
}

type OptimizationRequest struct {
	ID             string    `json:"id"`
	Classification string    `json:"classification"`
	EpisodeIDs     []string  `json:"episode_ids"`
	TaskHashes     []string  `json:"task_hashes"`
	Summary        string    `json:"summary"`
	CostApproved   bool      `json:"cost_approved"`
	ActionApproved bool      `json:"action_approved"`
	CreatedAt      time.Time `json:"created_at"`
}

func normalizeStrings(values []string) []string {
	set := map[string]bool{}
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			set[value] = true
		}
	}
	result := make([]string, 0, len(set))
	for value := range set {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func (e FeedbackEpisode) Validate() error {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.TaskHash) == "" || strings.TrimSpace(e.RevisionHash) == "" || strings.TrimSpace(e.Source) == "" {
		return errors.New("feedback episode requires id, task, revision and source")
	}
	if e.UserOutcome == "" {
		return errors.New("feedback episode requires user outcome")
	}
	return nil
}

func (c PreferenceCandidate) Validate() error {
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Statement) == "" || len(c.EpisodeIDs) == 0 {
		return errors.New("preference candidate requires id, statement and source episode")
	}
	if c.Scope != ScopeProject && c.Scope != ScopeGlobal {
		return errors.New("preference candidate requires project or global scope")
	}
	if c.Scope == ScopeGlobal && !c.ExplicitGlobal {
		return errors.New("global preference requires explicit user authorization")
	}
	if c.Kind != "" && c.Kind != PreferenceDelivery && c.Kind != PreferenceWorkflow {
		return errors.New("preference candidate has invalid kind")
	}
	return nil
}

// ExplicitPreferenceUseOutcome attributes feedback to a prior preference only
// when the user explicitly refers to that preference. General satisfaction,
// a passing test, or a model conclusion are deliberately insufficient: they
// cannot honestly establish that a personal working preference helped.
func ExplicitPreferenceUseOutcome(candidate PreferenceCandidate, raw string, outcome UserOutcome) (UseOutcome, string, bool) {
	text := strings.ToLower(strings.TrimSpace(raw))
	if text == "" || !explicitlyReferencesPreference(candidate.Statement, text) {
		return "", "", false
	}
	if containsAny(text, "不要", "别再", "不喜欢", "不需要", "改回", "不满意") {
		return UseRejected, "user explicitly rejected the previously presented preference", true
	}
	if outcome == OutcomeSatisfied || containsAny(text, "保留", "保持", "继续这样", "继续使用", "喜欢") {
		return UseHelped, "user explicitly kept the previously presented preference", true
	}
	return "", "", false
}

func explicitlyReferencesPreference(statement, raw string) bool {
	statement = strings.ToLower(strings.TrimSpace(statement))
	if statement == "" {
		return false
	}
	if strings.Contains(raw, statement) {
		return true
	}
	runes := []rune(statement)
	matched := 0
	seen := map[string]bool{}
	for size := 4; size >= 2; size-- {
		for start := 0; start+size <= len(runes); start++ {
			fragment := string(runes[start : start+size])
			if seen[fragment] || preferenceBoilerplate(fragment) {
				continue
			}
			seen[fragment] = true
			if strings.Contains(raw, fragment) {
				matched++
				if size >= 3 || matched >= 2 {
					return true
				}
			}
		}
	}
	return false
}

func preferenceBoilerplate(fragment string) bool {
	return containsAny(fragment, "以后", "希望", "使用", "这个", "这样", "说明", "方式", "保持")
}

func containsAny(value string, values ...string) bool {
	for _, candidate := range values {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func (c RevisionCandidate) Validate() error {
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.EpisodeID) == "" || strings.TrimSpace(c.TaskHash) == "" || strings.TrimSpace(c.RevisionHash) == "" {
		return errors.New("feedback revision candidate requires id, episode, task and revision")
	}
	if c.State != "needs_l1_confirmation" {
		return errors.New("feedback revision candidate must await L1 confirmation")
	}
	return nil
}

func (r RevisionResolution) Validate() error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.CandidateID) == "" {
		return errors.New("feedback revision resolution requires id and candidate")
	}
	if r.Decision != "confirmed" && r.Decision != "rejected" {
		return errors.New("feedback revision resolution must confirm or reject")
	}
	return nil
}

// ClassifyReply is intentionally conservative. It identifies an explicit
// response to AIP's optional delivery-feedback offer; it is not a general
// natural-language router and therefore must not treat ordinary chat as a
// preference or a repair request.
func ClassifyReply(raw string) (UserOutcome, []RoutingKind, bool) {
	text := strings.ToLower(strings.TrimSpace(raw))
	if text == "" {
		return OutcomeUnknown, nil, false
	}
	contains := func(values ...string) bool {
		for _, value := range values {
			if strings.Contains(text, value) {
				return true
			}
		}
		return false
	}
	if contains("跳过", "不用反馈", "无需反馈", "skip feedback") {
		return OutcomeSkipped, nil, true
	}
	if contains("不满意", "没有完成", "不符合", "不对", "需要调整", "需要修改", "改一下", "不喜欢") {
		return OutcomeUnsatisfied, classifyRoutes(text, contains), true
	}
	if contains("部分满意", "还可以", "但是", "不过", "仍然", "还需要") {
		return OutcomePartial, classifyRoutes(text, contains), true
	}
	if contains("满意", "没问题", "符合要求", "很好", "满意这次", "satisfied") {
		return OutcomeSatisfied, classifyRoutes(text, contains), true
	}
	if contains("希望保留", "以后都", "以后", "偏好", "习惯", "风格", "简洁", "详细", "希望你") {
		return OutcomeUnknown, classifyRoutes(text, contains), true
	}
	return OutcomeUnknown, nil, false
}

func classifyRoutes(text string, contains func(...string) bool) []RoutingKind {
	routes := make([]RoutingKind, 0, 3)
	if contains("不满意", "没有完成", "不符合", "不对", "调整", "修改", "改一下", "缺少", "漏") {
		routes = append(routes, RouteCurrentTask)
	}
	if contains("希望保留", "以后", "偏好", "习惯", "风格", "简洁", "详细", "解释") {
		routes = append(routes, RoutePreference)
	}
	if contains("aip", "系统", "agent", "模型", "能力", "优化") {
		routes = append(routes, RouteOptimization)
	}
	return normalizeKinds(routes)
}

// ExplicitPreference extracts only a user-authored future-work instruction.
// It deliberately avoids turning an entire mixed complaint into a preference;
// the raw episode remains available for L1 to interpret later.
func ExplicitPreference(raw string) (statement string, scope Scope, explicitGlobal bool, ok bool) {
	text := strings.TrimSpace(raw)
	lower := strings.ToLower(text)
	markers := []string{"希望保留", "以后都", "以后", "希望你", "我的偏好", "我习惯"}
	start := -1
	for _, marker := range markers {
		if index := strings.Index(lower, marker); index >= 0 && (start < 0 || index < start) {
			start = index
		}
	}
	if start < 0 {
		return "", "", false, false
	}
	statement = strings.TrimSpace(text[start:])
	statement = strings.Trim(statement, "。；;，, \t\r\n")
	if statement == "" {
		return "", "", false, false
	}
	explicitGlobal = strings.Contains(lower, "以后都") || strings.Contains(lower, "所有项目") || strings.Contains(lower, "全局")
	scope = ScopeProject
	if explicitGlobal {
		scope = ScopeGlobal
	}
	return statement, scope, explicitGlobal, true
}
