package native

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// finalizeGraphFailure projects a graph-level stop into the runtime result.
// The graph owns orchestration, but the runtime result remains the durable
// authority consumed by manifests, memory, and delivery diagnostics.
func finalizeGraphFailure(request aipruntime.ExecutionRequest, result aipruntime.ExecutionResult, instance graph.GraphInstance, receipt graph.NodeReceipt, runErr error) aipruntime.ExecutionResult {
	if runErr == nil {
		// Ready is an AIP product claim, not a Worker return value. A Worker may
		// report that its activity is done, but without Harness evidence the Run
		// remains in verification and cannot become completed or deliverable.
		if result.State == contract.StateReady && !result.Receipt.HarnessVerified {
			result.State = contract.StateVerifying
			result.CurrentNode = firstNonEmpty(result.CurrentNode, "verification")
			result.StopReason = "verification-required"
			result.NodeStopReason = result.StopReason
			result.Receipt = aipruntime.BuildVerificationReceipt(request, result)
		}
		return result
	}
	node, reason := graphFailureDetails(instance, receipt, runErr)
	// A failed node or Builder attempt is an execution fact. It pauses the
	// current Run for repair; it is not authority for terminating the Run.
	switch result.State {
	case contract.StateNeedsInput, contract.StateNeedsHumanReview, contract.StateRepair, contract.StateVerifying:
		// Preserve a more specific Host/runtime-owned resumable state. In
		// particular, a retained unverified candidate is not a failed patch that
		// should be sent through another Builder attempt.
	default:
		result.State = contract.StateRepair
	}
	if aipruntime.IsHumanPrerequisiteStop(reason) {
		result.State = contract.StateNeedsInput
	}
	result.CurrentNode = node
	result.StopReason = reason
	result.NodeStopReason = reason
	result.Receipt = aipruntime.BuildVerificationReceipt(request, result)
	return result
}

func graphFailureDetails(instance graph.GraphInstance, receipt graph.NodeReceipt, runErr error) (string, string) {
	node := ""
	reason := ""
	if receipt.Status == graph.Failed || receipt.Status == graph.Blocked {
		node = strings.TrimSpace(receipt.NodeID)
		reason = strings.TrimSpace(receipt.StopReason)
	}
	for _, candidate := range instance.Template.Nodes {
		state := instance.State[candidate.ID]
		if state.Status != graph.Failed && state.Status != graph.Blocked {
			continue
		}
		if node == "" {
			node = candidate.ID
		}
		if reason == "" {
			reason = strings.TrimSpace(state.Reason)
		}
		if node != "" && reason != "" {
			break
		}
	}
	if node == "" {
		node = "graph"
	}
	if reason == "" && runErr != nil {
		reason = strings.TrimSpace(runErr.Error())
	}
	if reason == "" {
		reason = "graph-stopped"
	}
	return node, reason
}

// buildTerminalL1DeliveryReport creates an honest, evidence-bound delivery
// explanation for every terminal graph state. A model may be unavailable at
// the point a graph stops, so this Host fallback deliberately reports only
// frozen scope, public execution facts, and retained candidate artifacts. It
// never turns an unfinished candidate into a verified completion.
func buildTerminalL1DeliveryReport(context graph.L1DeliveryContext, result aipruntime.ExecutionResult, publication graph.L3OutcomePublication, instance graph.GraphInstance, receipt graph.NodeReceipt, runErr error, repairScopes ...graph.RepairScope) graph.L1DeliveryReport {
	node, reason := graphFailureDetails(instance, receipt, runErr)
	repairScope := graph.RepairScope("")
	if len(repairScopes) > 0 {
		repairScope = repairScopes[0]
	}
	stopCategory := humanRepairScope(repairScope)
	if runErr == nil {
		if current := strings.TrimSpace(result.CurrentNode); current != "" {
			node = current
		}
		if stop := strings.TrimSpace(result.StopReason); stop != "" {
			reason = stop
		}
	}
	evidenceIDs := contract.NormalizeStrings(publication.EvidenceIDs)
	verificationFacts := terminalCommandFacts(publication.Commands)
	workerPaths, acceptancePaths := terminalDeliveryPaths(result, publication)
	changes := make([]graph.DeliveryFileChange, 0, len(workerPaths))
	for _, path := range workerPaths {
		kind := "modified"
		if containsDeliveryPath(context.CreatePaths, path) {
			kind = "created"
		}
		changes = append(changes, graph.DeliveryFileChange{
			Path:       path,
			ChangeKind: kind,
			Purpose:    "已保留在隔离工作区的候选实现",
			Details: []string{
				"候选尚未通过完整 Harness 与 Checker 验证",
				"当前终止原因：" + reason,
			},
			UserImpact:  []string{"该候选不能作为已完成结果使用"},
			EvidenceIDs: append([]string(nil), evidenceIDs...),
		})
	}
	verificationAssets := make([]graph.DeliveryFileChange, 0, len(acceptancePaths))
	for _, path := range acceptancePaths {
		kind := "modified"
		if containsDeliveryPath(context.CreatePaths, path) {
			kind = "created"
		}
		verificationAssets = append(verificationAssets, graph.DeliveryFileChange{
			Path:       path,
			ChangeKind: kind,
			Purpose:    "Verifier 冻结的验收资产，不属于 L3 实现代码",
			Details: []string{
				"用于验证冻结任务的可观察行为",
				"当前终止原因：" + reason,
			},
			UserImpact:  []string{"该验收资产说明 AIP 检查了什么，但不表示目标功能已经通过验证"},
			EvidenceIDs: append([]string(nil), evidenceIDs...),
		})
	}
	modules := []graph.DeliveryModule{}
	created := terminalCreatedPaths(context.CreatePaths, workerPaths)
	if len(created) > 0 {
		modules = append(modules, graph.DeliveryModule{
			Name:        "未验证候选模块",
			Purpose:     "承载冻结任务范围内尚待验证的新增行为",
			Files:       created,
			Functions:   []string{"功能仍待 Harness 和 Checker 验证"},
			EvidenceIDs: append([]string(nil), evidenceIDs...),
		})
	}
	claims := []graph.DeliveryClaim{{
		Statement:   "任务未达到 Harness 与 Checker 的双重验证，不能声明已完成或进入 ready。",
		Status:      graph.ClaimFailed,
		EvidenceIDs: append([]string(nil), evidenceIDs...),
	}}
	for _, fact := range verificationFacts {
		status := graph.ClaimPartial
		if strings.Contains(fact, "失败") || strings.Contains(fact, "超时") {
			status = graph.ClaimFailed
		}
		claims = append(claims, graph.DeliveryClaim{
			Statement:   fact,
			Status:      status,
			EvidenceIDs: append([]string(nil), evidenceIDs...),
		})
	}
	if len(workerPaths) > 0 || len(acceptancePaths) > 0 {
		claims = append(claims, graph.DeliveryClaim{
			Statement:   "最新候选实现与验收资产已保留，可在不改变冻结任务的前提下继续诊断或新建修订。",
			Status:      graph.ClaimPartial,
			EvidenceIDs: append([]string(nil), evidenceIDs...),
		})
	} else {
		claims = append(claims, graph.DeliveryClaim{
			Statement: "当前没有可交付的、已验证候选代码。",
			Status:    graph.ClaimUnknown,
		})
	}
	summary := terminalDeliverySummary(node, reason, verificationFacts)
	if stopCategory != "" {
		summary += " 停止类别：" + stopCategory + "。"
	}
	basis := append([]string{"冻结任务未被修改", "终止节点：" + node, "终止原因：" + reason}, verificationFacts...)
	if stopCategory != "" {
		basis = append(basis, "停止类别："+stopCategory)
	}
	return graph.L1DeliveryReport{
		WorkKind:           context.WorkKind,
		Summary:            summary,
		Modules:            modules,
		FileChanges:        changes,
		VerificationAssets: verificationAssets,
		Decisions: []graph.DeliveryDecision{{
			Choice:        "停止当前运行并保留证据",
			Why:           "Host 根据图状态和 Harness 结果停止，不能通过模型说明覆盖技术事实。",
			Basis:         basis,
			Benefits:      []string{"不把未验证候选误报为完成", "保留后续诊断所需的候选与证据"},
			Drawbacks:     []string{"用户暂时不能使用目标功能"},
			Alternatives:  []string{"在保留候选的基础上继续修正", "经用户确认后创建新的任务修订"},
			Risks:         []string{"候选仍可能包含未发现的实现或环境问题"},
			Mitigations:   []string{"重新运行冻结验收", "由 Harness 重新验证后再决定是否交付"},
			Reversibility: "候选位于隔离工作区；可以恢复冻结基线，或在新修订中继续使用。",
			EvidenceIDs:   append([]string(nil), evidenceIDs...),
		}},
		Forecast:    context.Forecast,
		Claims:      claims,
		Risks:       []string{"停止原因：" + reason},
		Rollback:    "恢复隔离工作区的冻结基线；候选检查点不会改变源项目。",
		EvidenceIDs: evidenceIDs,
	}
}

func humanRepairScope(scope graph.RepairScope) string {
	switch scope {
	case graph.RepairNoChange:
		return "没有证据支持继续修改代码"
	case graph.RepairLocal:
		return "局部实现问题，但可用尝试已结束"
	case graph.RepairStructural:
		return "当前实现方法存在结构性问题"
	case graph.RepairNonCode:
		return "环境或人工前提缺失"
	case graph.RepairSemantic:
		return "任务理解或冻结目标需要用户修订"
	case graph.RepairUnknown:
		return "现有证据不足以判断根因"
	default:
		return ""
	}
}

// terminalCommandFacts converts the already-redacted Harness command evidence
// into a concise, user-facing record for terminal deliveries. It intentionally
// uses only public evidence and extracts a final error line rather than copying
// a traceback that could expose workspace paths or private runtime details.
func terminalCommandFacts(commands []graph.PublicCommandEvidence) []string {
	facts := make([]string, 0, len(commands))
	for _, command := range commands {
		id := strings.TrimSpace(command.ID)
		if id == "" {
			continue
		}
		if command.TimedOut {
			facts = append(facts, "验证 "+id+" 超时，未获得可用结果。")
			continue
		}
		if command.ExitCode == 0 {
			facts = append(facts, "验证 "+id+" 通过（退出码 0）。")
			continue
		}
		fact := fmt.Sprintf("验证 %s 失败（退出码 %d）。", id, command.ExitCode)
		if summary := terminalCommandErrorSummary(command); summary != "" {
			fact += " 关键原因：" + summary
		}
		facts = append(facts, fact)
	}
	return contract.NormalizeStrings(facts)
}

func terminalCommandErrorSummary(command graph.PublicCommandEvidence) string {
	output := strings.TrimSpace(command.Stderr)
	if output == "" {
		output = strings.TrimSpace(command.Stdout)
	}
	if output == "" {
		return ""
	}
	lines := strings.FieldsFunc(output, func(r rune) bool { return r == '\n' || r == '\r' })
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" || strings.HasPrefix(line, "File ") || strings.HasPrefix(line, "Traceback") {
			continue
		}
		if len(line) > 280 {
			line = line[:280] + "..."
		}
		return line
	}
	return ""
}

func terminalDeliverySummary(node, reason string, verificationFacts []string) string {
	summary := "任务在 " + node + " 停止：" + humanTerminalStopReason(reason) + "。以下内容是可审计的终止说明，不是成功声明。"
	if len(verificationFacts) == 0 {
		return summary
	}
	return summary + " 实际验证：" + strings.Join(verificationFacts, " ")
}

func humanTerminalStopReason(reason string) string {
	if strings.TrimSpace(reason) == "user-cancelled" {
		return "用户已取消本轮任务"
	}
	return strings.TrimSpace(reason)
}

// buildPreExecutionTerminalL1DeliveryReport covers terminal states that occur
// before GraphRunner owns an ExecutionResult, such as unresolved value
// questions, scope rejection, or another pre-execution pause. It
// is a Host fallback rather than a model completion, so it never claims that
// code was written or that a requirement was verified.
func buildPreExecutionTerminalL1DeliveryReport(state contract.State, stage, reason, evidenceID string, needsInput bool) graph.L1DeliveryReport {
	stage = strings.TrimSpace(stage)
	reason = strings.TrimSpace(reason)
	evidenceIDs := []string{}
	if strings.TrimSpace(evidenceID) != "" {
		evidenceIDs = []string{strings.TrimSpace(evidenceID)}
	}
	claimStatus := graph.ClaimFailed
	claimStatement := "本次任务在进入完整代码执行前停止，尚未产生可验证的完成结果。"
	choice := "停止当前运行并保留证据"
	why := "Host 根据当前图状态和用户/环境事实停止；模型不能通过说明文字把未执行或未验证的工作声明为完成。"
	alternatives := []string{"修复或重试内部规划/运行时问题后，按相同冻结任务重新运行", "停止当前需求并保留证据"}
	mitigations := []string{"保持冻结边界", "由 Host/AIP 修复内部故障后再重新启动受控运行；不要求用户补充技术文件或命令"}
	if aipruntime.IsHumanPrerequisiteStop(reason) {
		claimStatus = graph.ClaimUnknown
		claimStatement = "本次任务等待用户完成本地运行前提；尚未启动可验证的代码执行。"
		choice = "完成本地运行前提后继续"
		why = "Host 已确认缺少的是用户控制的本地服务或运行环境，不是代码实现失败，也不需要用户替模型选择技术方案。"
		alternatives = []string{"启动所需本地服务后按相同冻结任务继续", "停止当前任务并保留已记录的环境证据"}
		mitigations = []string{"保持冻结目标、范围和验收不变", "不消耗 Builder Attempt，不修改候选代码"}
	} else if needsInput || state == contract.StateNeedsInput {
		claimStatus = graph.ClaimUnknown
		claimStatement = "本次任务等待用户决定或补充信息；尚未启动可验证的代码执行。"
		choice = "等待用户的明确决定"
		why = "当前缺少用户授权、价值取舍或必要的任务信息，继续执行会越过人—AI 协作边界。"
		alternatives = []string{"补充必要信息后重新运行", "创建新的任务修订或停止当前需求"}
		mitigations = []string{"保持冻结边界", "由用户提供下一步决定后再启动新的受控运行"}
	}
	return graph.L1DeliveryReport{
		Summary: "任务在 " + firstNonEmpty(stage, "准备阶段") + " 停止：" + humanTerminalStopReason(firstNonEmpty(reason, "未提供停止原因")) + "。以下是状态说明，不是成功声明。",
		Decisions: []graph.DeliveryDecision{{
			Choice: choice, Why: why,
			Basis:         []string{"停止阶段：" + firstNonEmpty(stage, "准备阶段"), "停止原因：" + firstNonEmpty(reason, "未提供停止原因")},
			Benefits:      []string{"不把未执行或未验证的工作误报为完成", "保留后续继续所需的事实记录"},
			Drawbacks:     []string{"用户尚未得到目标功能的可验证结果"},
			Alternatives:  alternatives,
			Risks:         []string{"在缺少确认或验证时继续执行会造成需求漂移或虚假完成"},
			Mitigations:   mitigations,
			Reversibility: "尚未写入源项目；可以直接重新开始或创建新修订。",
			EvidenceIDs:   evidenceIDs,
		}},
		Claims:      []graph.DeliveryClaim{{Statement: claimStatement, Status: claimStatus, EvidenceIDs: evidenceIDs}},
		Risks:       []string{"停止原因：" + firstNonEmpty(reason, "未提供停止原因")},
		Rollback:    "未对源项目应用修改；无需代码回滚。",
		EvidenceIDs: evidenceIDs,
	}
}

func terminalDeliveryPaths(result aipruntime.ExecutionResult, publication graph.L3OutcomePublication) (workerPaths, acceptancePaths []string) {
	acceptance := map[string]bool{}
	addAcceptance := func(paths []string) {
		for _, path := range paths {
			if path = strings.TrimSpace(path); path != "" {
				acceptance[path] = true
			}
		}
	}
	addAcceptance(publication.AcceptancePaths)
	for _, attempt := range result.Attempts {
		addAcceptance(attempt.AcceptancePaths)
	}

	for path := range acceptance {
		acceptancePaths = append(acceptancePaths, path)
	}
	worker := append([]string(nil), publication.WorkerChangedPaths...)
	if len(worker) == 0 {
		worker = append(worker, publication.ChangedPaths...)
	}
	for _, checkpoint := range result.CandidateCheckpoints {
		worker = append(worker, checkpoint.ChangedPaths...)
	}
	for _, attempt := range result.Attempts {
		worker = append(worker, attempt.DeliveryPaths...)
		worker = append(worker, attempt.ChangedPaths...)
	}
	for _, path := range worker {
		if path = strings.TrimSpace(path); path != "" && !acceptance[path] {
			workerPaths = append(workerPaths, path)
		}
	}
	return contract.NormalizeStrings(workerPaths), contract.NormalizeStrings(acceptancePaths)
}

func terminalCreatedPaths(createPaths, paths []string) []string {
	created := make([]string, 0, len(paths))
	for _, path := range paths {
		if containsDeliveryPath(createPaths, path) {
			created = append(created, path)
		}
	}
	return contract.NormalizeStrings(created)
}

func containsDeliveryPath(paths []string, candidate string) bool {
	for _, path := range paths {
		if filepath.ToSlash(filepath.Clean(path)) == filepath.ToSlash(filepath.Clean(candidate)) {
			return true
		}
	}
	return false
}

func persistExecutionArtifacts(store *aipruntime.SessionStore, request aipruntime.ExecutionRequest, result aipruntime.ExecutionResult) (string, error) {
	resultPath, err := store.WriteJSON("execution-result.json", result)
	if err != nil {
		return "", err
	}
	if len(result.FinalDiff) > 0 {
		if _, err := store.Write("delivery.diff", result.FinalDiff); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(request.ArtifactsDir) == "" {
		return resultPath, nil
	}
	data, err := json.MarshalIndent(result.Receipt, "", "  ")
	if err != nil {
		return "", err
	}
	if err := aipruntime.WriteArtifact(filepath.Join(request.ArtifactsDir, "verification-receipt.json"), append(data, '\n')); err != nil {
		return "", err
	}
	return resultPath, nil
}
