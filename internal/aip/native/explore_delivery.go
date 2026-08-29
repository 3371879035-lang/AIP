package native

import (
	"strings"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// completeExplore deliberately ends before scope materialization, the Agent
// execution loop, or Harness verification. Explore is useful for shaping a
// project idea, but it must never look like a partially executed coding run.
func (c *Coordinator) completeExplore(store *aipruntime.SessionStore, budget *adapter.BudgetMeter, brief contract.IdeaBrief, draft contract.IntentDraft, policy InteractionPolicy) error {
	report := buildExploreL1DeliveryReport(brief, draft, policy)
	if _, err := store.WriteJSON("l1-terminal-delivery-report.json", report); err != nil {
		return err
	}
	if err := store.Record("l1.delivery.explore", "l1-terminal-delivery-report.json", "read-only-exploration-complete"); err != nil {
		return err
	}
	if err := c.transition(store, budget, contract.StateNeedsInput, "explore", "explore.completed", "read-only-exploration-complete", false); err != nil {
		return err
	}
	if err := store.UpdateResult("explore", "read-only-exploration-complete", "", "", 0); err != nil {
		return err
	}
	c.emitL1DeliveryReport(report, string(policy.Delivery))
	return nil
}

func buildExploreL1DeliveryReport(brief contract.IdeaBrief, draft contract.IntentDraft, policy InteractionPolicy) graph.L1DeliveryReport {
	goal := strings.TrimSpace(draft.Goal)
	if goal == "" {
		goal = strings.TrimSpace(brief.IntentSummary)
	}
	if goal == "" {
		goal = "当前项目想法"
	}
	requirements := make([]string, 0, len(draft.Requirements))
	for _, item := range draft.Requirements {
		if value := strings.TrimSpace(item.Description); value != "" {
			requirements = append(requirements, value)
		}
	}
	if len(requirements) == 0 {
		requirements = append(requirements, strings.TrimSpace(brief.IntentSummary))
	}
	requirements = contract.NormalizeStrings(requirements)
	evidence := []string{"source:user-request", "idea-brief.json", "intent-draft.json"}
	summary := "已完成只读探索：已把你的想法整理为可继续讨论的目标和边界；本轮没有创建、修改或运行项目代码。"
	if brief.StateChangeRequired != nil && !*brief.StateChangeRequired {
		summary = "已按你确认的只读目标停止工程执行；本轮没有创建、修改或运行项目代码。"
	}
	var factClaims []graph.DeliveryClaim
	for _, fact := range brief.Facts {
		statement := strings.TrimSpace(fact.Statement)
		if statement == "" {
			continue
		}
		factEvidence := []string{"idea-brief.json"}
		if evidenceID := strings.TrimSpace(fact.Evidence); evidenceID != "" {
			factEvidence = append(factEvidence, evidenceID)
			evidence = append(evidence, evidenceID)
		}
		factClaims = append(factClaims, graph.DeliveryClaim{Statement: statement, Status: graph.ClaimPartial, EvidenceIDs: factEvidence})
	}
	if len(factClaims) > 0 {
		summary += " 只读证据已记录在交付声明中；这些是诊断依据，不是 Harness 验证过的代码结果。"
	}
	why := "当前请求被路由为探索；在用户明确要求执行前，AIP 不会自行创建工程、选择技术实现或修改文件。"
	if brief.StateChangeRequired != nil && !*brief.StateChangeRequired {
		why = "用户确认的最终含义是只读分析；AIP 因此撤销了先前的执行准入，并没有冻结或运行工程任务。"
	}
	if policy.Explanation == ExplanationFoundational {
		summary += " 这意味着现在只是把“想做什么”说清楚，尚未进入“怎样实现”的工程执行。"
	}
	return graph.L1DeliveryReport{
		Summary: summary,
		Decisions: []graph.DeliveryDecision{{
			Choice:        "保持只读探索",
			Why:           why,
			Basis:         append([]string{"探索目标：" + goal}, requirements...),
			Benefits:      []string{"可以先校正目标与边界", "不会把可行性讨论误变成代码改动"},
			Drawbacks:     []string{"本轮不产生可运行实现或 Harness 验证结果"},
			Alternatives:  []string{"继续补充可观察结果后开始执行", "要求 AIP 先做更具体的方案或调研"},
			Risks:         []string{"在未冻结验收前，任何技术方案都仍是建议，不是已验证结论"},
			Mitigations:   []string{"下一轮只需说明希望开始实现，或补充希望观察到的结果与不能触碰的边界"},
			Reversibility: "没有写入项目；可直接继续讨论或重新定义目标。",
			EvidenceIDs:   evidence,
		}},
		Claims: append([]graph.DeliveryClaim{
			{Statement: "已记录本次探索的目标与需求线索：" + goal, Status: graph.ClaimPartial, EvidenceIDs: evidence},
			{Statement: "尚未进入 Agent 执行、Harness 验证或 ready 状态。", Status: graph.ClaimUnknown, EvidenceIDs: evidence},
		}, factClaims...),
		Risks:       []string{"本轮只读，不代表任何代码、训练或外部平台方案已经可行。"},
		Rollback:    "未修改项目，无需回滚。",
		EvidenceIDs: contract.NormalizeStrings(evidence),
	}
}
