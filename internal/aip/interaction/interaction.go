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
	Chat    Disposition = "chat"
	Explore Disposition = "explore"
	Clarify Disposition = "clarify"
	Run     Disposition = "run"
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
}

// Result carries the user-visible response and, only for persistent work or a
// clarification of such work, a user-meaningful contract draft.
type Result struct {
	Disposition     Disposition         `json:"disposition"`
	Message         string              `json:"message"`
	Contract        *work.ContractDraft `json:"task_contract,omitempty"`
	UnderstandingID string              `json:"-"`
	// TurnID identifies the committed interaction that produced this result.
	// It is outside the model protocol and lets idempotent retries return the
	// original correlation identity.
	TurnID string `json:"-"`
	// Observations are host-captured tool results, never model-submitted task meaning.
	Observations []string `json:"-"`
}

// Validate checks result structure. It does not route by keyword or user type.
func Validate(result Result) error {
	if strings.TrimSpace(result.Message) == "" {
		return fmt.Errorf("interaction message is required")
	}
	switch result.Disposition {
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
			return fmt.Errorf("clarify requires a task contract with exactly one unresolved decision")
		}
		if err := work.ValidateProvisionalDraft(*result.Contract); err != nil {
			return err
		}
		if len(result.Contract.UnresolvedDecisions) != 1 {
			return fmt.Errorf("clarify requires exactly one unresolved decision")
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
