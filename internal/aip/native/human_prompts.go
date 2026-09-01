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
		c.setStatusWithAxes(contract.StateRejected, "rejected", "user rejected result", false, budget, runStatusAxes{
			Run: contract.RunStateCancelled, Delivery: contract.DeliveryStateCandidate, Verification: contract.VerificationStateVerified,
		})
		return deliveryOutcome{Decision: contract.DeliveryReject, UserAcceptanceKnown: true}, nil
	case "接受并写回":
		receipt, applyErr := aipruntime.ApplyDelivery(ctx, workspace.SourceRoot, workspace.SourceSnapshot, patch, commands, filepath.Join(store.Dir, "delivery-backup"))
		if applyErr != nil {
			return deliveryOutcome{}, c.block(store, budget, contract.StateNeedsHumanReview, "delivery", applyErr.Error(), true, contract.DeliveryStateCandidate, contract.VerificationStateVerified)
		}
		if _, err := store.WriteJSON("delivery-receipt.json", receipt); err != nil {
			_ = aipruntime.RollbackDelivery(workspace.SourceRoot, receipt)
			return deliveryOutcome{}, c.block(store, budget, contract.StateNeedsHumanReview, "delivery", err.Error(), true, contract.DeliveryStateCandidate, contract.VerificationStateVerified)
		}
		if store.Status.State != contract.StateReady {
			if err := store.Transition(contract.StateReady, "delivery.candidate_ready", "verification-receipt.json", "verified candidate accepted for writeback"); err != nil {
				_ = aipruntime.RollbackDelivery(workspace.SourceRoot, receipt)
				return deliveryOutcome{}, err
			}
		}
		if err := store.Transition(contract.StateAccepted, "delivery.accepted", "delivery-receipt.json", "verified after writeback"); err != nil {
			rollbackErr := aipruntime.RollbackDelivery(workspace.SourceRoot, receipt)
			blockErr := c.block(store, budget, contract.StateNeedsHumanReview, "delivery", "delivery state could not be saved after writeback", true, contract.DeliveryStateCandidate, contract.VerificationStateVerified)
			return deliveryOutcome{}, errors.Join(err, rollbackErr, blockErr)
		}
		c.setStatusWithAxes(contract.StateAccepted, "accepted", "", false, budget, runStatusAxes{
			Run: contract.RunStateCompleted, Delivery: contract.DeliveryStateDelivered, Verification: contract.VerificationStateVerified,
		})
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

func askScope(ctx context.Context, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error), proposal contract.ScopeProposal) (bool, error) {
	facts := proposal.RiskFacts
	parts := make([]string, 0, 5)
	if facts.AffectedPathCount > 0 {
		parts = append(parts, fmt.Sprintf("这次会在当前项目的隔离工作区影响 %d 个路径", facts.AffectedPathCount))
	}
	if facts.ExistingWriteCount > 0 {
		parts = append(parts, fmt.Sprintf("修改 %d 个现有路径", facts.ExistingWriteCount))
	}
	if facts.CreateCount > 0 {
		parts = append(parts, fmt.Sprintf("新增 %d 个路径", facts.CreateCount))
	}
	if len(proposal.CommandIDs) > 0 {
		parts = append(parts, fmt.Sprintf("运行 %d 个本地执行或验证步骤", len(proposal.CommandIDs)))
	}
	if facts.DataLeavesMachine {
		parts = append(parts, "会有数据离开本机")
	}
	if facts.UsesCredentials {
		parts = append(parts, "会使用凭据")
	}
	if len(facts.ExternalSideEffects) > 0 {
		parts = append(parts, "会影响项目外部的系统")
	}
	prompt := strings.Join(parts, "；") + "。是否继续？"
	answers, err := ask(ctx, []event.AskQuestion{{
		ID: "aip-scope", Header: "AIP 执行确认", Prompt: prompt,
		Options: []event.AskOption{
			{Label: "继续执行", Description: "仍受当前 AIP 授权边界和既有沙箱限制，不会因执行器请求而扩大权限。"},
			{Label: "不执行", Description: "取消本次任务，不修改源项目。"},
		},
	}})
	if err != nil || len(answers) != 1 || len(answers[0].Selected) != 1 {
		return false, errors.New("AIP execution decision was not answered")
	}
	return answers[0].Selected[0] == "继续执行", nil
}

func aipActionAuthorizer(interactive bool, ask func(context.Context, []event.AskQuestion) ([]event.AskAnswer, error)) func(context.Context, contract.ScopeRiskFacts) (bool, error) {
	return func(ctx context.Context, facts contract.ScopeRiskFacts) (bool, error) {
		if !interactive || ask == nil {
			return false, errors.New("AIP action decision requires an interactive Host")
		}
		return askScope(ctx, ask, contract.ScopeProposal{Risk: contract.ScopeHigh, RiskFacts: facts})
	}
}
