package interaction

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/aip/work"
)

const conversationSchema = 1

type conversationState struct {
	Schema                     int             `json:"schema"`
	ConversationID             string          `json:"conversation_id"`
	PendingUnderstandingID     string          `json:"pending_understanding_id,omitempty"`
	PendingUnderstandingTurnID string          `json:"pending_understanding_turn_id,omitempty"`
	MessageCount               int             `json:"message_count"`
	Turns                      []committedTurn `json:"turns,omitempty"`
}

type committedTurn struct {
	Sequence        uint64              `json:"sequence"`
	RequestID       string              `json:"request_id"`
	RequestHash     string              `json:"request_hash"`
	TurnID          string              `json:"turn_id"`
	UserInput       string              `json:"user_input,omitempty"`
	ModelInput      string              `json:"model_input,omitempty"`
	Disposition     Disposition         `json:"disposition"`
	Message         string              `json:"message"`
	Contract        *work.ContractDraft `json:"task_contract,omitempty"`
	UnderstandingID string              `json:"understanding_id,omitempty"`
	Observations    []string            `json:"observations,omitempty"`
	ObservedTools   []toolObservation   `json:"observed_tools,omitempty"`
}

func newConversationState(conversationID string) conversationState {
	return conversationState{Schema: conversationSchema, ConversationID: conversationID}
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
	}
	return nil
}

func (state conversationState) committed(request Request) (Result, bool, error) {
	if strings.TrimSpace(request.RequestID) == "" {
		return Result{}, false, nil
	}
	want, err := requestHash(request)
	if err != nil {
		return Result{}, false, err
	}
	for _, turn := range state.Turns {
		if turn.RequestID != request.RequestID {
			continue
		}
		if turn.RequestHash != want {
			return Result{}, false, fmt.Errorf("%w: request ID was already committed with different input", ErrInteractionSemantics)
		}
		return turn.result(), true, nil
	}
	return Result{}, false, nil
}

func (state *conversationState) commit(request Request, modelInput string, result Result, observed []toolObservation) error {
	if strings.TrimSpace(request.RequestID) == "" {
		return fmt.Errorf("persistent AIP interaction requires a request ID")
	}
	hash, err := requestHash(request)
	if err != nil {
		return err
	}
	if _, found, err := state.committed(request); err != nil || found {
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: request ID is already committed", ErrInteractionSemantics)
	}
	state.Turns = append(state.Turns, committedTurn{
		Sequence: uint64(len(state.Turns) + 1), RequestID: request.RequestID, RequestHash: hash,
		TurnID: request.TurnID, UserInput: request.UserInput, ModelInput: modelInput,
		Disposition: result.Disposition, Message: result.Message,
		Contract: cloneContract(result.Contract), UnderstandingID: result.UnderstandingID,
		Observations:  append([]string(nil), result.Observations...),
		ObservedTools: append([]toolObservation(nil), observed...),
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
		Disposition: turn.Disposition, Message: turn.Message,
		Contract: cloneContract(turn.Contract), UnderstandingID: turn.UnderstandingID, TurnID: turn.TurnID,
		Observations: append([]string(nil), turn.Observations...),
	}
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
func ContinuationFingerprint(conversationID, runID string) (string, error) {
	payload := struct {
		Kind           string `json:"kind"`
		ConversationID string `json:"conversation_id"`
		RunID          string `json:"run_id"`
	}{Kind: "continue_run", ConversationID: strings.TrimSpace(conversationID), RunID: strings.TrimSpace(runID)}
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

func requestHash(request Request) (string, error) {
	return RequestFingerprint(request)
}

func cloneContract(contract *work.ContractDraft) *work.ContractDraft {
	if contract == nil {
		return nil
	}
	copy := *contract
	copy.ObservableResults = append([]string(nil), contract.ObservableResults...)
	copy.Constraints = append([]string(nil), contract.Constraints...)
	copy.NonGoals = append([]string(nil), contract.NonGoals...)
	copy.UnresolvedDecisions = append([]string(nil), contract.UnresolvedDecisions...)
	return &copy
}

func validHash(value string) bool {
	if !strings.HasPrefix(value, "sha256:") || len(value) != len("sha256:")+sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "sha256:"))
	return err == nil
}
