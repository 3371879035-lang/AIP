package interaction

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

const conversationSchema = 1

type conversationState struct {
	Schema                     int             `json:"schema"`
	ConversationID             string          `json:"conversation_id"`
	PendingUnderstandingID     string          `json:"pending_understanding_id,omitempty"`
	PendingUnderstandingTurnID string          `json:"pending_understanding_turn_id,omitempty"`
	MessageCount               int             `json:"message_count"`
	Turns                      []committedTurn `json:"turns,omitempty"`
	WorkInputs                 []workInput     `json:"work_inputs,omitempty"`
}

// Pending messages belong to the conversation, not a second Run lifecycle.
type workInput struct {
	RequestID          string               `json:"request_id"`
	RunID              string               `json:"run_id"`
	Text               string               `json:"text"`
	AfterTurn          uint64               `json:"after_turn"`
	Consumed           bool                 `json:"consumed,omitempty"`
	Inputs             []work.InputArtifact `json:"inputs,omitempty"`
	CandidateOnly      *bool                `json:"candidate_only,omitempty"`
	DeliveryContractID string               `json:"delivery_contract_id,omitempty"`
	DeliverySource     string               `json:"delivery_source,omitempty"`
}

type committedTurn struct {
	Sequence               uint64              `json:"sequence"`
	RequestID              string              `json:"request_id"`
	RequestHash            string              `json:"request_hash"`
	TurnID                 string              `json:"turn_id"`
	UserInput              string              `json:"user_input,omitempty"`
	ModelInput             string              `json:"model_input,omitempty"`
	Disposition            Disposition         `json:"disposition"`
	RunID                  string              `json:"run_id,omitempty"`
	BaseContractID         string              `json:"base_contract_id,omitempty"`
	Lesson                 string              `json:"lesson,omitempty"`
	Message                string              `json:"message"`
	Contract               *work.ContractDraft `json:"task_contract,omitempty"`
	UnderstandingID        string              `json:"understanding_id,omitempty"`
	ConfirmedUnderstanding bool                `json:"confirmed_understanding,omitempty"`
	// Decode old handoff projections without rebuilding a second working context.
	Observations  json.RawMessage      `json:"observations,omitempty"`
	ObservedTools json.RawMessage      `json:"observed_tools,omitempty"`
	Inputs        []work.InputArtifact `json:"inputs,omitempty"`
}

func newConversationState(conversationID string) conversationState {
	return conversationState{Schema: conversationSchema, ConversationID: conversationID}
}

// Projections share placement, not visibility: only consumed inputs enter the
// rebuilt model transcript. Indexes preserve queue order without copying inputs.
func (state conversationState) inputPositions() map[uint64][]int {
	positions := make(map[uint64][]int, min(len(state.WorkInputs), len(state.Turns)+1))
	for index, input := range state.WorkInputs {
		positions[input.AfterTurn] = append(positions[input.AfterTurn], index)
	}
	return positions
}

func (state conversationState) validate(conversationID string) error {
	if state.Schema != conversationSchema || strings.TrimSpace(state.ConversationID) == "" || state.ConversationID != conversationID || state.MessageCount < 0 {
		return fmt.Errorf("conversation metadata identity is invalid")
	}
	if (state.PendingUnderstandingID == "") != (state.PendingUnderstandingTurnID == "") {
		return fmt.Errorf("conversation pending understanding is incomplete")
	}
	seenRequests := make(map[string]struct{}, len(state.Turns))
	for index, turn := range state.Turns {
		if turn.Sequence != uint64(index+1) || strings.TrimSpace(turn.RequestID) == "" ||
			strings.TrimSpace(turn.TurnID) == "" || !validHash(turn.RequestHash) {
			return fmt.Errorf("conversation turn %d is invalid", index+1)
		}
		if _, exists := seenRequests[turn.RequestID]; exists {
			return fmt.Errorf("conversation request %q is committed more than once", turn.RequestID)
		}
		seenRequests[turn.RequestID] = struct{}{}
		if err := Validate(turn.result()); err != nil {
			return fmt.Errorf("conversation turn %d result is invalid: %w", index+1, err)
		}
		if turn.ConfirmedUnderstanding && (turn.Contract == nil || turn.UnderstandingID == "" || (turn.Disposition != Run && turn.Disposition != Continue)) {
			return fmt.Errorf("conversation turn %d confirmation is invalid", index+1)
		}
	}
	for _, input := range state.WorkInputs {
		if input.CandidateOnly != nil && (!input.Consumed || strings.TrimSpace(input.DeliveryContractID) == "" || strings.TrimSpace(input.DeliverySource) == "" || !strings.Contains(input.Text, input.DeliverySource)) ||
			input.CandidateOnly == nil && (input.DeliveryContractID != "" || input.DeliverySource != "") {
			return fmt.Errorf("work input delivery preference lacks its user source")
		}
		if err := work.ValidateInputArtifacts(input.Inputs); err != nil {
			return err
		}
		if strings.TrimSpace(input.RequestID) == "" || strings.TrimSpace(input.RunID) == "" || (strings.TrimSpace(input.Text) == "" && len(input.Inputs) == 0) || input.AfterTurn > uint64(len(state.Turns)) {
			return fmt.Errorf("conversation work input is invalid")
		}
		if _, exists := seenRequests[input.RequestID]; exists {
			return fmt.Errorf("conversation request %q is duplicated", input.RequestID)
		}
		seenRequests[input.RequestID] = struct{}{}
	}
	return nil
}

func (state conversationState) committed(request Request) (Result, bool, error) {
	if strings.TrimSpace(request.RequestID) == "" {
		return Result{}, false, nil
	}
	for _, input := range state.WorkInputs {
		if input.RequestID == request.RequestID {
			return Result{}, false, fmt.Errorf("%w: request ID already belongs to work input", ErrInteractionSemantics)
		}
	}
	for _, turn := range state.Turns {
		if turn.RequestID != request.RequestID {
			continue
		}
		want, err := RequestFingerprint(request)
		if err != nil {
			return Result{}, false, err
		}
		if turn.RequestHash != want {
			return Result{}, false, fmt.Errorf("%w: request ID was already committed with different input", ErrInteractionSemantics)
		}
		return turn.result(), true, nil
	}
	return Result{}, false, nil
}

func (state *conversationState) commit(request Request, modelInput string, result Result) error {
	if strings.TrimSpace(request.RequestID) == "" {
		return fmt.Errorf("persistent AIP interaction requires a request ID")
	}
	if _, found, err := state.committed(request); err != nil || found {
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: request ID is already committed", ErrInteractionSemantics)
	}
	hash, err := RequestFingerprint(request)
	if err != nil {
		return err
	}
	state.Turns = append(state.Turns, committedTurn{
		Sequence: uint64(len(state.Turns) + 1), RequestID: request.RequestID, RequestHash: hash,
		TurnID: request.TurnID, UserInput: request.UserInput, ModelInput: modelInput,
		Disposition: result.Disposition, Message: result.Message, RunID: result.RunID, BaseContractID: result.BaseContractID, Lesson: result.Lesson,
		Contract: result.Contract.Clone(), UnderstandingID: result.UnderstandingID,
		ConfirmedUnderstanding: request.ConfirmUnderstandingID != "",
		Inputs:                 append([]work.InputArtifact(nil), request.Inputs...),
	})
	if result.Disposition == Clarify && result.Contract != nil {
		state.PendingUnderstandingID = result.UnderstandingID
		state.PendingUnderstandingTurnID = request.TurnID
	} else if request.InReplyToTurnID != "" || request.ConfirmUnderstandingID != "" || result.Disposition == Run {
		state.PendingUnderstandingID = ""
		state.PendingUnderstandingTurnID = ""
	}
	return nil
}

func (turn committedTurn) result() Result {
	return Result{
		Disposition: turn.Disposition, Message: turn.Message, RunID: turn.RunID, BaseContractID: turn.BaseContractID, Lesson: turn.Lesson,
		Contract: turn.Contract.Clone(), UnderstandingID: turn.UnderstandingID, TurnID: turn.TurnID,
	}
}

// The conversation retains the model's explanation. Product metadata stays
// in committedTurn; the Host supplies current work facts separately.
func conversationReply(result Result) provider.Message {
	return provider.Message{Role: provider.RoleAssistant, Content: result.Message}
}

// RequestFingerprint identifies the user-controlled semantics of one
// top-level request without including generated correlation IDs.
func RequestFingerprint(request Request) (string, error) {
	payload := struct {
		UserInput              string               `json:"user_input"`
		InReplyToTurnID        string               `json:"in_reply_to_turn_id,omitempty"`
		ConfirmUnderstandingID string               `json:"confirm_understanding_id,omitempty"`
		Workspace              string               `json:"workspace,omitempty"`
		Inputs                 []work.InputArtifact `json:"inputs,omitempty"`
		AuthorityFingerprint   string               `json:"authority_fingerprint,omitempty"`
	}{
		UserInput: request.UserInput, InReplyToTurnID: request.InReplyToTurnID,
		ConfirmUnderstandingID: request.ConfirmUnderstandingID,
		Workspace:              request.Workspace, Inputs: append([]work.InputArtifact(nil), request.Inputs...),
		AuthorityFingerprint: request.AuthorityFingerprint,
	}
	return fingerprint(payload, "AIP interaction request")
}

// ContinuationFingerprint identifies the exact Run targeted by one explicit
// continuation request. Generated Turn IDs are deliberately excluded so a
// transport retry can recover the first committed result.
func ContinuationFingerprint(conversationID, runID string, verificationOnly bool) (string, error) {
	payload := struct {
		Kind             string `json:"kind"`
		ConversationID   string `json:"conversation_id"`
		RunID            string `json:"run_id"`
		VerificationOnly bool   `json:"verification_only,omitempty"`
	}{Kind: "continue_run", ConversationID: strings.TrimSpace(conversationID), RunID: strings.TrimSpace(runID), VerificationOnly: verificationOnly}
	if payload.ConversationID == "" || payload.RunID == "" {
		return "", fmt.Errorf("continuation fingerprint requires conversation and Run IDs")
	}
	return fingerprint(payload, "AIP continuation request")
}

func fingerprint(payload any, label string) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", label, err)
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func validHash(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
