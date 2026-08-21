package native

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/control"
	"reasonix/internal/event"
)

type deliveryOutcome struct {
	Decision            contract.DeliveryDecision `json:"decision"`
	UserAcceptanceKnown bool                      `json:"user_acceptance_known"`
	UserAccepted        bool                      `json:"user_accepted"`
}

// awaitDelivery is the human-facing part of the native runtime. Its labels are
// stable UTF-8 decision tokens returned by the existing Reasonix Ask component.
func (c *Coordinator) awaitDelivery(ctx context.Context, req control.AIPRunRequest, store *aipruntime.SessionStore, budget *adapter.BudgetMeter, workspace aipruntime.Workspace, commands []aipruntime.CommandSpec, patch []byte) (deliveryOutcome, error) {
	if _, enabled, err := bootstrapExperimentContractFromRequest(req.RawInput); err != nil {
		return deliveryOutcome{}, err
	} else if enabled {
		// Bootstrap experiments use their source platform as a compatibility
		// reference. Their verified candidate remains isolated and is never
		// offered as a writeback to that source.
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	}
	if !req.Interactive || req.Ask == nil {
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	}
	answers, err := req.Ask(ctx, []event.AskQuestion{{
		ID: "aip-result", Header: "AIP 验收", Prompt: "隔离环境中的修改已通过真实验证。你希望如何处理结果？",
		Options: []event.AskOption{
			{Label: "保留隔离结果", Description: "不修改源项目，保留补丁和证据。"},
			{Label: "接受并写回", Description: "重新核对源文件哈希，写回后再次运行可信验证。"},
			{Label: "拒绝结果", Description: "不修改源项目。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return deliveryOutcome{}, errors.New("AIP result acceptance was not answered")
	}
	switch answers[0].Selected[0] {
	case "保留隔离结果":
		return deliveryOutcome{Decision: contract.DeliveryKeep}, nil
	case "拒绝结果":
		if err := store.Transition(contract.StateRejected, "delivery.rejected", "", "user rejected result"); err != nil {
			return deliveryOutcome{}, err
		}
		c.setStatus(contract.StateRejected, "rejected", "user rejected result", false, budget)
		return deliveryOutcome{Decision: contract.DeliveryReject, UserAcceptanceKnown: true}, nil
	case "接受并写回":
		receipt, applyErr := aipruntime.ApplyDelivery(ctx, workspace.SourceRoot, workspace.SourceSnapshot, patch, commands, filepath.Join(store.Dir, "delivery-backup"))
		if applyErr != nil {
			return deliveryOutcome{}, c.stop(store, budget, contract.StateNeedsHumanReview, "delivery", applyErr.Error(), false)
		}
		if _, err := store.WriteJSON("delivery-receipt.json", receipt); err != nil {
			return deliveryOutcome{}, c.stop(store, budget, contract.StateNeedsHumanReview, "delivery", err.Error(), false)
		}
		if err := store.Transition(contract.StateAccepted, "delivery.accepted", "delivery-receipt.json", "verified after writeback"); err != nil {
			return deliveryOutcome{}, err
		}
		c.setStatus(contract.StateAccepted, "accepted", "", false, budget)
		return deliveryOutcome{Decision: contract.DeliveryAccept, UserAcceptanceKnown: true, UserAccepted: true}, nil
	default:
		return deliveryOutcome{}, errors.New("unknown AIP delivery decision")
	}
}

func askGuidance(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), unknown contract.IntentUnknown) (string, error) {
	options := make([]event.AskOption, 0, len(unknown.Options))
	for _, option := range unknown.Options {
		description := option.Outcome + "；代价：" + option.Tradeoff
		if option.Recommended {
			description = "推荐：" + description
		}
		options = append(options, event.AskOption{Label: option.Label, Description: description})
	}
	answers, err := ask(ctx, []event.AskQuestion{{ID: unknown.ID, Header: "AIP 需求确认", Prompt: unknown.Question, Options: options}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return "", errors.New("intent guidance was not answered")
	}
	return answers[0].Selected[0], nil
}

func askScope(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), proposal contract.ScopeProposal) error {
	prompt := fmt.Sprintf("是否批准修改 %s，并运行验证命令 %s？", strings.Join(proposal.WritePaths, ", "), strings.Join(proposal.CommandIDs, ", "))
	answers, err := ask(ctx, []event.AskQuestion{{
		ID: "aip-scope", Header: "AIP 范围", Prompt: prompt,
		Options: []event.AskOption{
			{Label: "批准精确范围", Description: "只允许列出的文件和验证命令。"},
			{Label: "保留隔离结果", Description: "不启动 Builder。"},
			{Label: "拒绝请求", Description: "停止本次任务。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 || answers[0].Selected[0] != "批准精确范围" {
		return errors.New("scope was not approved")
	}
	return nil
}
