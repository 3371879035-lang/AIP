// Package interaction owns the explicit result of one top-level AIP turn.
package interaction

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

// Disposition records what actually formed during one top-level turn.
type Disposition string

const (
	Chat     Disposition = "chat"
	Explore  Disposition = "explore"
	Clarify  Disposition = "clarify"
	Run      Disposition = "run"
	Continue Disposition = "continue"
)

// Request is the AIP-owned context for one parent-conversation turn. Authority
// is ephemeral and may only expose the already registered inputs and workspace
// granted for this exact turn.
type Request struct {
	ConversationID         string
	RequestID              string
	TurnID                 string
	UserInput              string
	InReplyToTurnID        string
	ConfirmUnderstandingID string
	Workspace              string
	Inputs                 []work.InputArtifact
	Authority              authority.Grant
	// AuthorityFingerprint binds request idempotency to the complete
	// normalized product selection. The interaction Grant is intentionally
	// narrower and cannot represent later Run write/process capabilities.
	AuthorityFingerprint string
	// WorkContext is a fresh Host projection, not another persisted conversation state.
	WorkContext string
	// ValidateResult lets the Host reject a proposal before it becomes a committed turn.
	ValidateResult func(Result) error `json:"-"`
}

// Result carries the user-visible response and, only for persistent work or a
// clarification of such work, a user-meaningful contract draft.
type Result struct {
	Disposition     Disposition         `json:"disposition"`
	Message         string              `json:"message"`
	Lesson          string              `json:"lesson,omitempty"` // optional memory reference, outside the contract
	Contract        *work.ContractDraft `json:"task_contract,omitempty"`
	RunID           string              `json:"run_id,omitempty"`
	BaseContractID  string              `json:"base_contract_id,omitempty"`
	UnderstandingID string              `json:"-"`
	// TurnID identifies the committed interaction that produced this result.
	// It is outside the model protocol and lets idempotent retries return the
	// original correlation identity.
	TurnID string `json:"-"`
}

// Validate checks result structure. It does not route by keyword or user type.
func Validate(result Result) error {
	if strings.TrimSpace(result.Message) == "" {
		return fmt.Errorf("interaction message is required")
	}
	if result.Disposition != Continue && result.Disposition != Clarify && result.RunID != "" {
		return fmt.Errorf("only continuation or clarification may target an existing Run")
	}
	if result.BaseContractID != "" && (result.RunID == "" || result.Contract == nil) {
		return fmt.Errorf("task revision requires an existing Run and a complete proposal")
	}
	if result.RunID != "" && result.Contract != nil && result.BaseContractID == "" {
		return fmt.Errorf("task revision requires the current contract identity")
	}
	switch result.Disposition {
	case Continue:
		if strings.TrimSpace(result.RunID) == "" {
			return fmt.Errorf("continuation requires an existing Run")
		}
		if result.Contract != nil {
			if err := work.ValidateDraft(*result.Contract); err != nil {
				return err
			}
			if len(result.Contract.UnresolvedDecisions) != 0 {
				return fmt.Errorf("task revision cannot contain unresolved decisions")
			}
		}
	case Chat:
		if result.Contract != nil {
			return fmt.Errorf("chat must not create a task contract")
		}
	case Explore:
		if result.Contract != nil {
			return fmt.Errorf("explore must not create a persistent task contract")
		}
	case Clarify:
		if result.Contract == nil {
			return fmt.Errorf("clarify requires a task contract")
		}
		if err := work.ValidateProvisionalDraft(*result.Contract); err != nil {
			return err
		}
		if len(result.Contract.UnresolvedDecisions) > 1 {
			return fmt.Errorf("clarify permits at most one unresolved decision")
		}
		if len(result.Contract.UnresolvedDecisions) == 0 {
			return work.ValidateDraft(*result.Contract)
		}
	case Run:
		if result.Contract == nil {
			return fmt.Errorf("run requires a task contract")
		}
		if err := work.ValidateDraft(*result.Contract); err != nil {
			return err
		}
		if len(result.Contract.UnresolvedDecisions) != 0 {
			return fmt.Errorf("run cannot begin with unresolved decisions")
		}
	default:
		return fmt.Errorf("unknown or missing interaction disposition %q", result.Disposition)
	}
	return nil
}
