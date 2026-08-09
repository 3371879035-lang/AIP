package graph

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ContextBank identifies why a memory item may matter to the next decision.
// The Method bank is AIP-specific: a coding agent must keep its L2 work
// package separate from facts, constraints, and prior execution episodes.
type ContextBank string

const (
	ContextGoal       ContextBank = "goal"
	ContextTaskState  ContextBank = "task_state"
	ContextConstraint ContextBank = "constraint"
	ContextMethod     ContextBank = "method"
	ContextEpisodic   ContextBank = "episodic"
	ContextReference  ContextBank = "reference"
	// ContextPreference contains user-approved or tentative working habits.
	// It stays distinct from goal/constraint facts so a personal style cannot
	// silently alter frozen acceptance or technical truth.
	ContextPreference ContextBank = "preference"
)

type ContextPresentation string

const (
	ContextFocal   ContextPresentation = "focal"
	ContextAmbient ContextPresentation = "ambient"
	ContextHidden  ContextPresentation = "hidden"
)

// ContextItem is an atomic, evidence-backed memory candidate. It deliberately
// stores a single primary decision function and never includes private role
// transcripts or hidden validation source.
type ContextItem struct {
	ID           string           `json:"id"`
	Bank         ContextBank      `json:"bank"`
	Summary      string           `json:"summary"`
	Ambient      string           `json:"ambient"`
	RevisionHash string           `json:"revision_hash,omitempty"`
	EvidenceIDs  []string         `json:"evidence_ids"`
	VisibleTo    []Responsibility `json:"visible_to"`
	Relevance    int              `json:"relevance"`
	Invalidated  bool             `json:"invalidated,omitempty"`
}

// ContextRequest is a role's bounded request against shared memory. The host
// owns visibility, revision and budget checks; a model can only raise demand
// or request already-authorized IDs.
type ContextRequest struct {
	Responsibility Responsibility      `json:"responsibility"`
	TaskHash       string              `json:"task_hash"`
	RevisionHash   string              `json:"revision_hash"`
	TokenBudget    int                 `json:"token_budget"`
	BankDemand     map[ContextBank]int `json:"bank_demand,omitempty"`
	RequestedIDs   []string            `json:"requested_ids,omitempty"`
}

type ContextDecision struct {
	ItemID       string              `json:"item_id"`
	Bank         ContextBank         `json:"bank"`
	Presentation ContextPresentation `json:"presentation"`
	Reason       string              `json:"reason"`
	TokenCost    int                 `json:"token_cost"`
}

// ContextArbitrationReceipt records what shared memory was eligible and how
// it was presented. It is audit evidence, not a role transcript.
type ContextArbitrationReceipt struct {
	Request     ContextRequest    `json:"request"`
	Decisions   []ContextDecision `json:"decisions"`
	ContextHash string            `json:"context_hash"`
}

// ContextArbitrationView is the prompt-ready projection. Focal content is
// detailed; ambient content is a compact cue; hidden items are absent.
type ContextArbitrationView struct {
	Responsibility Responsibility `json:"responsibility"`
	TaskHash       string         `json:"task_hash"`
	RevisionHash   string         `json:"revision_hash"`
	Focal          []ContextItem  `json:"focal"`
	Ambient        []ContextItem  `json:"ambient"`
	Hash           string         `json:"hash"`
}

func (r ContextRequest) Validate() error {
	if r.Responsibility != ResponsibilityL1 && r.Responsibility != ResponsibilityL2 && r.Responsibility != ResponsibilityL3 {
		return errors.New("context request requires L1, L2 or L3")
	}
	if strings.TrimSpace(r.TaskHash) == "" || strings.TrimSpace(r.RevisionHash) == "" {
		return errors.New("context request requires task and revision hashes")
	}
	if r.TokenBudget <= 0 {
		return errors.New("context request requires a positive token budget")
	}
	for bank, demand := range r.BankDemand {
		if !validContextBank(bank) || demand < 0 || demand > 3 {
			return fmt.Errorf("invalid demand for context bank %q", bank)
		}
	}
	return nil
}

func (i ContextItem) Validate() error {
	if strings.TrimSpace(i.ID) == "" || !validContextBank(i.Bank) || strings.TrimSpace(i.Summary) == "" {
		return errors.New("context item requires id, bank and summary")
	}
	if len(i.EvidenceIDs) == 0 || len(i.VisibleTo) == 0 {
		return errors.New("context item requires evidence and explicit visibility")
	}
	if i.Relevance < 0 || i.Relevance > 3 {
		return errors.New("context item relevance must be between 0 and 3")
	}
	for _, role := range i.VisibleTo {
		if role != ResponsibilityL1 && role != ResponsibilityL2 && role != ResponsibilityL3 {
			return fmt.Errorf("invalid context item visibility role %q", role)
		}
	}
	return nil
}

func validContextBank(bank ContextBank) bool {
	switch bank {
	case ContextGoal, ContextTaskState, ContextConstraint, ContextMethod, ContextEpisodic, ContextReference, ContextPreference:
		return true
	default:
		return false
	}
}

// Arbitrate performs deterministic eligibility and presentation selection.
// Goal and Constraint items are protected from ordinary decay until explicit
// invalidation. Relevance and bank demand only rank already-visible items.
func Arbitrate(request ContextRequest, candidates []ContextItem) (ContextArbitrationView, ContextArbitrationReceipt, error) {
	if err := request.Validate(); err != nil {
		return ContextArbitrationView{}, ContextArbitrationReceipt{}, err
	}
	requested := make(map[string]bool, len(request.RequestedIDs))
	for _, id := range request.RequestedIDs {
		requested[strings.TrimSpace(id)] = true
	}
	type ranked struct {
		item      ContextItem
		priority  int
		protected bool
	}
	eligible := make([]ranked, 0, len(candidates))
	for _, item := range candidates {
		if err := item.Validate(); err != nil {
			return ContextArbitrationView{}, ContextArbitrationReceipt{}, fmt.Errorf("context item %q: %w", item.ID, err)
		}
		if item.Invalidated || !visibleTo(item, request.Responsibility) {
			continue
		}
		if item.RevisionHash != "" && item.RevisionHash != request.RevisionHash && item.Bank != ContextReference && item.Bank != ContextEpisodic {
			continue
		}
		protected := (item.Bank == ContextGoal || item.Bank == ContextConstraint) && !item.Invalidated
		priority := item.Relevance + request.BankDemand[item.Bank]
		if requested[item.ID] {
			priority += 4
		}
		if protected {
			priority += 8
		}
		eligible = append(eligible, ranked{item: normalizeContextItem(item), priority: priority, protected: protected})
	}
	sort.Slice(eligible, func(i, j int) bool {
		if eligible[i].priority != eligible[j].priority {
			return eligible[i].priority > eligible[j].priority
		}
		return eligible[i].item.ID < eligible[j].item.ID
	})
	// Reserve the compact form of every later protected item before choosing a
	// focal form for the current item. Otherwise the first long Goal can spend
	// the entire budget and make a later frozen Constraint disappear.
	protectedAmbientAfter := make([]int, len(eligible))
	reserved := 0
	for index := len(eligible) - 1; index >= 0; index-- {
		protectedAmbientAfter[index] = reserved
		if eligible[index].protected {
			reserved += contextTokenCost(eligible[index].item.Ambient)
		}
	}

	view := ContextArbitrationView{Responsibility: request.Responsibility, TaskHash: request.TaskHash, RevisionHash: request.RevisionHash}
	receipt := ContextArbitrationReceipt{Request: request}
	used := 0
	for index, candidate := range eligible {
		focalCost := contextTokenCost(candidate.item.Summary)
		ambientCost := contextTokenCost(candidate.item.Ambient)
		reserveAfter := protectedAmbientAfter[index]
		presentation := ContextHidden
		reason := "outside-current-decision-budget"
		cost := 0
		if used+focalCost+reserveAfter <= request.TokenBudget && (candidate.protected || candidate.priority >= 3) {
			presentation, reason, cost = ContextFocal, "protected-or-decision-relevant", focalCost
			view.Focal = append(view.Focal, candidate.item)
			used += focalCost
		} else if used+ambientCost+reserveAfter <= request.TokenBudget {
			presentation, reason, cost = ContextAmbient, "compact-context-cue", ambientCost
			ambient := candidate.item
			ambient.Summary = ambient.Ambient
			view.Ambient = append(view.Ambient, ambient)
			used += ambientCost
		} else if candidate.protected {
			return ContextArbitrationView{}, ContextArbitrationReceipt{}, fmt.Errorf("token budget cannot present protected %s item %q", candidate.item.Bank, candidate.item.ID)
		}
		receipt.Decisions = append(receipt.Decisions, ContextDecision{ItemID: candidate.item.ID, Bank: candidate.item.Bank, Presentation: presentation, Reason: reason, TokenCost: cost})
	}
	hash, err := HashJSON(struct {
		Responsibility Responsibility `json:"responsibility"`
		TaskHash       string         `json:"task_hash"`
		RevisionHash   string         `json:"revision_hash"`
		Focal          []ContextItem  `json:"focal"`
		Ambient        []ContextItem  `json:"ambient"`
	}{view.Responsibility, view.TaskHash, view.RevisionHash, view.Focal, view.Ambient})
	if err != nil {
		return ContextArbitrationView{}, ContextArbitrationReceipt{}, err
	}
	view.Hash, receipt.ContextHash = hash, hash
	return view, receipt, nil
}

func visibleTo(item ContextItem, role Responsibility) bool {
	for _, visible := range item.VisibleTo {
		if visible == role {
			return true
		}
	}
	return false
}

func normalizeContextItem(item ContextItem) ContextItem {
	item.ID = strings.TrimSpace(item.ID)
	item.Summary = strings.TrimSpace(item.Summary)
	item.Ambient = strings.TrimSpace(item.Ambient)
	if item.Ambient == "" {
		item.Ambient = item.Summary
	}
	item.EvidenceIDs = append([]string(nil), item.EvidenceIDs...)
	item.VisibleTo = append([]Responsibility(nil), item.VisibleTo...)
	sort.Strings(item.EvidenceIDs)
	sort.Slice(item.VisibleTo, func(i, j int) bool { return item.VisibleTo[i] < item.VisibleTo[j] })
	return item
}

func contextTokenCost(value string) int {
	value = strings.TrimSpace(value)
	if value == "" {
		return 1
	}
	return max(1, (len([]rune(value))+3)/4)
}
