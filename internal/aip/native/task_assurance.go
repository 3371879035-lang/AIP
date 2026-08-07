package native

import (
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
)

// assessTaskVector converts currently observable task facts into the minimum
// assurance level. Unknown dimensions remain zero rather than turning model
// confidence into a claim of low risk.
func assessTaskVector(draft contract.IntentDraft, proposal contract.ScopeProposal, commands []aipruntime.CommandSpec) graph.TaskVector {
	return assessTaskAssurance("", draft, proposal, commands).Vector
}

// taskAssuranceAssessment preserves the mechanical signals behind the chosen
// assurance floor. Models may propose a higher level, but neither a model nor
// a prompt may erase an observed risk signal.
type taskAssuranceAssessment struct {
	Vector  graph.TaskVector `json:"task_vector"`
	Signals []string         `json:"signals"`
}

// assessTaskAssurance includes explicit user-requested external or irreversible
// operations in the deterministic task vector. These requests require a
// stronger runtime path even when the initial source scope happens to be small.
func assessTaskAssurance(rawInput string, draft contract.IntentDraft, proposal contract.ScopeProposal, commands []aipruntime.CommandSpec) taskAssuranceAssessment {
	writeCount := len(proposal.WritePaths) + len(proposal.CreatePaths)
	behaviorRisk := behaviorChangeRisk(rawInput, draft)
	createRisk := createPathRisk(len(proposal.CreatePaths))
	assessment := taskAssuranceAssessment{Vector: graph.TaskVector{
		Ambiguity:            countRisk(len(draft.Unknowns)),
		Scope:                scopeRisk(writeCount),
		VerificationGap:      verificationRisk(len(commands)),
		Novelty:              maxRisk(behaviorRisk, createRisk),
		ExecutionInstability: crossFileRisk(writeCount),
	}}
	assessment.Vector.IrreversibilityRisk, assessment.Vector.ExternalDependency, assessment.Signals = requestRiskSignals(rawInput)
	if research := reflection.AssessResearch(researchSignals(rawInput)); research.Required {
		// Requested or unstable external knowledge needs the A3 reflection path
		// even when the eventual code edit is small. It is not a license to add
		// dependencies or expand scope; it only requires attributed research.
		assessment.Vector.Novelty = maxRisk(assessment.Vector.Novelty, 2)
		for _, reason := range research.Reasons {
			assessment.Signals = append(assessment.Signals, "required-research:"+reason)
		}
	}
	if behaviorRisk > 0 {
		assessment.Signals = append(assessment.Signals, "new-or-changed-observable-behavior")
	}
	if createRisk > 0 {
		assessment.Signals = append(assessment.Signals, "new-file-in-scope")
	}
	return assessment
}

// behaviorChangeRisk keeps A0 for mechanical, behavior-preserving work. A
// frozen task that asks for an observable result is at least A1: it requires
// independent pre-change failure evidence rather than a worker's assertion
// that the requested behavior was implemented.
func behaviorChangeRisk(rawInput string, draft contract.IntentDraft) int {
	if len(draft.Requirements) == 0 && len(draft.ObservableOutcomes) == 0 {
		return 0
	}
	input := strings.ToLower(strings.TrimSpace(rawInput + "\n" + draft.RawRequest))
	for _, marker := range []string{
		"behavior-preserving", "no behavior change", "do not change behavior", "refactor only", "format only", "rename only",
		"\u4ec5\u91cd\u6784", "\u4ec5\u683c\u5f0f\u5316", "\u4ec5\u91cd\u547d\u540d", "\u4fdd\u6301\u884c\u4e3a\u4e0d\u53d8", "\u4e0d\u6539\u53d8\u884c\u4e3a",
	} {
		if strings.Contains(input, marker) {
			return 0
		}
	}
	return 1
}

func maxRisk(left, right int) int {
	if right > left {
		return right
	}
	return left
}

func requestRiskSignals(rawInput string) (irreversibility, externalDependency int, signals []string) {
	input := strings.ToLower(strings.TrimSpace(rawInput))
	if input == "" {
		return 0, 0, nil
	}
	for _, phrase := range []string{
		"删除", "移除", "清空", "覆盖", "迁移数据库", "生产环境", "发布到生产", "drop database",
		"truncate", "overwrite", "production deploy", "deploy to production",
		"密钥", "凭据", "私人数据", "个人数据", "secret", "credential", "private data",
	} {
		if strings.Contains(input, phrase) && operationIsRequested(input, phrase) {
			irreversibility = 2
			signals = append(signals, "requested-irreversible-or-sensitive-operation:"+phrase)
			break
		}
	}
	if irreversibility == 0 {
		for _, phrase := range []string{"delete", "remove"} {
			if strings.Contains(input, phrase) && operationIsRequested(input, phrase) && destructiveTargetRequested(input, phrase) {
				irreversibility = 2
				signals = append(signals, "requested-irreversible-or-sensitive-operation:"+phrase)
				break
			}
		}
	}
	for _, phrase := range []string{
		"安装", "新增依赖", "添加依赖", "npm install", "pip install", "go get", "mcp", "第三方服务",
		"外部服务", "外部 api", "external api", "third-party", "install dependency", "add dependency",
	} {
		if strings.Contains(input, phrase) && operationIsRequested(input, phrase) {
			externalDependency = 2
			signals = append(signals, "requested-external-capability:"+phrase)
			break
		}
	}
	return irreversibility, externalDependency, signals
}

// destructiveTargetRequested keeps source-level refactors reversible inside
// AIP's isolated worktree. "Remove the class method" should require normal
// verification, not the same A4 gate as deleting user data or a directory.
func destructiveTargetRequested(input, phrase string) bool {
	for offset := 0; ; {
		index := strings.Index(input[offset:], phrase)
		if index < 0 {
			return false
		}
		index += offset
		start := strings.LastIndexAny(input[:index], ".;\n\r\u3002") + 1
		end := len(input)
		if next := strings.IndexAny(input[index+len(phrase):], ".;\n\r\u3002"); next >= 0 {
			end = index + len(phrase) + next
		}
		clause := input[start:end]
		for _, target := range []string{
			" data", "database", "record", "account", "file", "folder", "directory", "disk", "drive", "workspace",
			"数据", "数据库", "文件", "目录", "磁盘", "账户",
		} {
			if strings.Contains(clause, target) {
				return true
			}
		}
		offset = index + len(phrase)
	}
}

// operationIsRequested distinguishes an action the user asks for from the
// same action named as a boundary. The task vector is a safety floor, so a
// broad keyword match must not turn "do not delete" into a request to delete.
func operationIsRequested(input, phrase string) bool {
	for offset := 0; ; {
		index := strings.Index(input[offset:], phrase)
		if index < 0 {
			return false
		}
		index += offset
		if !clauseProhibitsOperation(input, phrase, index, index+len(phrase)) {
			return true
		}
		offset = index + len(phrase)
	}
}

func clauseProhibitsOperation(input, phrase string, actionStart, actionEnd int) bool {
	start := strings.LastIndexAny(input[:actionStart], ".;\n\r\u3002") + 1
	end := len(input)
	if next := strings.IndexAny(input[actionEnd:], ".;\n\r\u3002"); next >= 0 {
		end = actionEnd + next
	}
	clause := input[start:end]
	for _, prefix := range []string{"不", "不要", "禁止", "不得", "不应", "无需"} {
		if strings.Contains(clause, prefix+phrase) {
			return true
		}
	}
	for _, marker := range []string{
		"do not", "don't", "must not", "should not", "never", "without", "no ",
		"\u4e0d\u8981", "\u7981\u6b62", "\u4e0d\u5f97", "\u4e0d\u5e94", "\u65e0\u9700",
	} {
		if strings.Contains(clause, marker) {
			return true
		}
	}
	return false
}

func countRisk(count int) int {
	switch {
	case count <= 0:
		return 0
	case count == 1:
		return 1
	case count == 2:
		return 2
	default:
		return 3
	}
}

func scopeRisk(count int) int {
	switch {
	case count <= 1:
		return 0
	case count <= 3:
		return 1
	case count <= 8:
		return 2
	default:
		return 3
	}
}

func verificationRisk(commandCount int) int {
	if commandCount == 0 {
		return 3
	}
	return 0
}

func createPathRisk(count int) int {
	if count == 0 {
		return 0
	}
	return 1
}

func crossFileRisk(count int) int {
	if count > 3 {
		return 2
	}
	if count > 1 {
		return 1
	}
	return 0
}
