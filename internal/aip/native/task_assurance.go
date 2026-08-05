package native

import (
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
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
	assessment := taskAssuranceAssessment{Vector: graph.TaskVector{
		Ambiguity:            countRisk(len(draft.Unknowns)),
		Scope:                scopeRisk(writeCount),
		VerificationGap:      verificationRisk(len(commands)),
		Novelty:              createPathRisk(len(proposal.CreatePaths)),
		ExecutionInstability: crossFileRisk(writeCount),
	}}
	assessment.Vector.IrreversibilityRisk, assessment.Vector.ExternalDependency, assessment.Signals = requestRiskSignals(rawInput)
	return assessment
}

func requestRiskSignals(rawInput string) (irreversibility, externalDependency int, signals []string) {
	input := strings.ToLower(strings.TrimSpace(rawInput))
	if input == "" {
		return 0, 0, nil
	}
	for _, phrase := range []string{
		"删除", "移除", "清空", "覆盖", "迁移数据库", "生产环境", "发布到生产", "drop database",
		"delete", "remove", "truncate", "overwrite", "production deploy", "deploy to production",
		"密钥", "凭据", "私人数据", "个人数据", "secret", "credential", "private data",
	} {
		if strings.Contains(input, phrase) && operationIsRequested(input, phrase) {
			irreversibility = 2
			signals = append(signals, "requested-irreversible-or-sensitive-operation:"+phrase)
			break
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
		if !clauseProhibitsOperation(input, index, index+len(phrase)) {
			return true
		}
		offset = index + len(phrase)
	}
}

func clauseProhibitsOperation(input string, actionStart, actionEnd int) bool {
	start := strings.LastIndexAny(input[:actionStart], ".;\n\r\u3002") + 1
	end := len(input)
	if next := strings.IndexAny(input[actionEnd:], ".;\n\r\u3002"); next >= 0 {
		end = actionEnd + next
	}
	clause := input[start:end]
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
