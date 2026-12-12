package host

import (
	"context"
	"fmt"
	"os"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
	"reasonix/internal/tool"
)

type workInputOwner interface {
	QueueInput(string, string, string, string, ...work.InputArtifact) error
	ReceiveInput(context.Context, string, string, []provider.Message) ([]provider.Message, error)
	HasPendingInput(string, string) (bool, error)
	WorkInputArtifacts(string, string) ([]work.InputArtifact, error)
	WorkMemory(string, authority.Grant, string) ([]string, string)
	DeliveryPreference(string, string, string, bool) (bool, error)
	DeliveryPreferenceTool(string, string, string) tool.Tool
}

// QueueInput uses the active owner's conversation lease. It cannot start a
// second loop, replace a contract, or grant permissions from user text.
func (h *TurnHost) QueueInput(ctx context.Context, conversationID, runID, requestID, text string, specs ...work.InputSpec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(requestID) == "" || (strings.TrimSpace(text) == "" && len(specs) == 0) {
		return fmt.Errorf("request ID and input are required")
	}
	h.activityMu.Lock()
	activity := h.activities[runID]
	accepting := activity != nil && activity.conversationID == conversationID && activity.acceptingInput
	h.activityMu.Unlock()
	if !accepting {
		return fmt.Errorf("work is not accepting input; keep the message and submit after it stops")
	}
	owner, ok := h.dependencies.Decider.(workInputOwner)
	if !ok {
		return fmt.Errorf("conversation does not support work input")
	}
	if _, found, err := h.dependencies.Store.FindRunRequest(ctx, h.dependencies.WorkGovernor, conversationID, requestID); err != nil {
		return err
	} else if found {
		return fmt.Errorf("request ID already belongs to a work request")
	}
	var inputs []work.InputArtifact
	if len(specs) != 0 {
		grant, err := h.dependencies.Store.LoadAuthority(h.dependencies.AuthorityGovernor, h.dependencies.WorkGovernor, runID)
		if err != nil {
			return err
		}
		for _, spec := range specs {
			if !grant.AllowsReadPath(spec.Path) || !grant.AllowsDisclosurePath(spec.Path) {
				return fmt.Errorf("attachment is outside current read or model-disclosure Authority")
			}
		}
		inputs, err = work.RegisterInputs(specs, func(path string) error {
			if !grant.AllowsReadPath(path) || !grant.AllowsDisclosurePath(path) {
				return fmt.Errorf("resolved attachment is outside current Authority")
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, input := range inputs {
			if !grant.AllowsReadPath(input.Path) || !grant.AllowsDisclosurePath(input.Path) {
				return fmt.Errorf("resolved attachment is outside current Authority")
			}
		}
		contract, err := h.dependencies.Store.LoadCurrentTaskContract(h.dependencies.WorkGovernor, runID)
		if err != nil {
			return err
		}
		for _, original := range contract.Inputs() {
			for _, input := range inputs {
				oldInfo, oldErr := os.Stat(original.Path)
				newInfo, newErr := os.Stat(input.Path)
				if oldErr == nil && newErr == nil && os.SameFile(oldInfo, newInfo) && (input.SHA256 != original.SHA256 || input.Size != original.Size) {
					return fmt.Errorf("attachment replaces an existing task input; a task revision is required")
				}
			}
		}
	}
	h.activityMu.Lock()
	defer h.activityMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if current := h.activities[runID]; current != activity || !activity.acceptingInput {
		return fmt.Errorf("work stopped accepting input; keep the message and attachments")
	}
	return owner.QueueInput(conversationID, runID, requestID, text, inputs...)
}

func (h *TurnHost) setInputIntake(runID string, accepting bool) {
	h.activityMu.Lock()
	defer h.activityMu.Unlock()
	if activity := h.activities[runID]; activity != nil {
		activity.acceptingInput = accepting
	}
}
