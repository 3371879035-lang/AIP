package native

import (
	"errors"
	"fmt"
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
	Vector         graph.TaskVector        `json:"task_vector"`
	Signals        []string                `json:"signals"`
	UserPreference userAssurancePreference `json:"user_preference,omitempty"`
	Resolution     string                  `json:"resolution,omitempty"`
}

// userAssurancePreference is an explicit user choice about how much of the
// AIP responsibility graph to run. It is separate from the task vector: a
// user may ask for more scrutiny, while a request for less scrutiny cannot
// erase Host-observed risk.
type userAssurancePreference struct {
	Explicit  bool                 `json:"explicit"`
	Mode      string               `json:"mode,omitempty"`
	Requested graph.AssuranceLevel `json:"requested_assurance,omitempty"`
}

func parseUserAssurancePreference(rawInput string) (userAssurancePreference, error) {
	_, preference, err := splitUserAssurancePreference(rawInput)
	return preference, err
}

func splitUserAssurancePreference(rawInput string) (string, userAssurancePreference, error) {
	prefixes := []string{
		"aip execution mode:",
		"aip assurance:",
		"aip mode:",
		"aip 执行模式:",
		"aip执行模式:",
		"aip 模式:",
	}
	var selected userAssurancePreference
	taskLines := make([]string, 0, strings.Count(rawInput, "\n")+1)
	for _, rawLine := range strings.Split(rawInput, "\n") {
		line := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(rawLine, "：", ":")))
		value := ""
		matched := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(line, prefix) {
				matched = true
				value = strings.TrimSpace(strings.TrimPrefix(line, prefix))
				break
			}
		}
		if !matched {
			taskLines = append(taskLines, rawLine)
			continue
		}
		if value == "" {
			return "", userAssurancePreference{}, errors.New("AIP execution mode requires a value")
		}
		preference, ok := assurancePreferenceValue(value)
		if !ok {
			return "", userAssurancePreference{}, fmt.Errorf("unknown AIP execution mode %q", value)
		}
		if selected.Explicit && selected.Requested != preference.Requested {
			return "", userAssurancePreference{}, fmt.Errorf("conflicting AIP execution modes %q and %q", selected.Mode, preference.Mode)
		}
		selected = preference
	}
	return strings.TrimSpace(strings.Join(taskLines, "\n")), selected, nil
}

func assurancePreferenceValue(value string) (userAssurancePreference, bool) {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	values := map[string]userAssurancePreference{
		"a0":            {Explicit: true, Mode: "light", Requested: graph.AssuranceA0},
		"light":         {Explicit: true, Mode: "light", Requested: graph.AssuranceA0},
		"轻量":            {Explicit: true, Mode: "light", Requested: graph.AssuranceA0},
		"a1":            {Explicit: true, Mode: "verified", Requested: graph.AssuranceA1},
		"verified":      {Explicit: true, Mode: "verified", Requested: graph.AssuranceA1},
		"验收":            {Explicit: true, Mode: "verified", Requested: graph.AssuranceA1},
		"a2":            {Explicit: true, Mode: "planned", Requested: graph.AssuranceA2},
		"planned":       {Explicit: true, Mode: "planned", Requested: graph.AssuranceA2},
		"plan":          {Explicit: true, Mode: "planned", Requested: graph.AssuranceA2},
		"规划":            {Explicit: true, Mode: "planned", Requested: graph.AssuranceA2},
		"a3":            {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"full":          {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"complete":      {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"完整":            {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"l1/l2/l3":      {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"完整 l1/l2/l3":   {Explicit: true, Mode: "full", Requested: graph.AssuranceA3},
		"a4":            {Explicit: true, Mode: "manual", Requested: graph.AssuranceA4},
		"manual":        {Explicit: true, Mode: "manual", Requested: graph.AssuranceA4},
		"manual review": {Explicit: true, Mode: "manual", Requested: graph.AssuranceA4},
		"人工复核":          {Explicit: true, Mode: "manual", Requested: graph.AssuranceA4},
	}
	preference, ok := values[value]
	return preference, ok
}

func resolveUserAssurancePreference(vector graph.TaskVector, preference userAssurancePreference) (graph.AssuranceLevel, string, error) {
	floor, err := vector.MinimumAssurance()
	if err != nil {
		return "", "", err
	}
	if !preference.Explicit {
		return floor, "host-and-model-selected", nil
	}
	if preference.Requested == graph.AssuranceA4 {
		return graph.AssuranceA4, "user-required-manual-review", nil
	}
	if graph.AtLeast(floor, preference.Requested) {
		if floor == preference.Requested {
			return floor, "user-request-matched-floor", nil
		}
		return floor, "deterministic-floor-retained", nil
	}
	resolved, err := vector.ResolveAssurance(preference.Requested)
	if err != nil {
		return "", "", err
	}
	return resolved, "user-raised-assurance", nil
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

// assessUnscopedTaskAssurance is used before L2 has selected exact files. A
// from-zero or explicitly experimental request must not be misclassified as a
// cheap A0 merely because its eventual CreatePaths are not known yet. It raises
// only the minimum planning floor; it grants no additional authority.
func assessUnscopedTaskAssurance(rawInput string, draft contract.IntentDraft, commands []aipruntime.CommandSpec) taskAssuranceAssessment {
	assessment := assessTaskAssurance(rawInput, draft, contract.ScopeProposal{}, commands)
	lower := strings.ToLower(rawInput + "\n" + draft.RawRequest)
	for _, marker := range []string{
		"from zero", "from scratch", "new experiment", "new project", "create a new", "build a new",
		"从零", "新实验", "创建实验", "新项目", "从头", "训练", "训练平台",
	} {
		if !strings.Contains(lower, marker) {
			continue
		}
		assessment.Vector.Scope = maxRisk(assessment.Vector.Scope, 2)
		assessment.Vector.Novelty = maxRisk(assessment.Vector.Novelty, 2)
		assessment.Signals = append(assessment.Signals, "unscoped-new-or-experimental-work:"+marker)
		break
	}
	return assessment
}

// l2ResearchActivated makes browsing an optional L2 capability rather than a
// permanent part of every programming request. The Host activates it only for
// an A3-level task or when the user expressly asks for planning or current
// external research. L2 remains read-only either way.
func l2ResearchActivated(rawInput string, assurance graph.AssuranceLevel) bool {
	if graph.AtLeast(assurance, graph.AssuranceA3) {
		return true
	}
	return explicitL2SupportRequested(rawInput)
}

// explicitResearchRequested recognizes an affirmative request for external
// research. A boundary such as "不联网" is not a request to browse. This is
// deliberately shared by the reflection and L2 activation paths so a
// negated network constraint cannot accidentally turn a local task into a
// research task.
func explicitResearchRequested(rawInput string) bool {
	return requestedOperationMentioned(rawInput,
		"搜索", "联网", "调研", "github", "research", "look up", "search the web",
	)
}

// explicitL2SupportRequested includes the broader planning vocabulary that
// can justify a read-only L2 method view. It still respects local negations:
// "不要查文档" and "不需要方案" do not activate L2 by themselves.
func explicitL2SupportRequested(rawInput string) bool {
	return requestedOperationMentioned(rawInput,
		"联网", "搜索", "查找", "查阅", "调研", "研究", "先规划", "详细规划", "方案", "github", "官方文档", "文档", "research", "search", "plan", "documentation", "api", "sdk", "mcp", "skill",
	)
}

func requestedOperationMentioned(rawInput string, markers ...string) bool {
	input := strings.ToLower(rawInput)
	for _, marker := range markers {
		marker = strings.ToLower(marker)
		if strings.Contains(input, marker) && operationIsRequested(input, marker) {
			return true
		}
	}
	return false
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
		"删除", "移除", "清空", "迁移数据库", "生产环境", "发布到生产", "drop database",
		"truncate", "overwrite", "production deploy", "deploy to production",
		"密钥", "凭据", "私人数据", "个人数据", "secret", "credential", "private data",
	} {
		if strings.Contains(input, phrase) && operationIsRequested(input, phrase) {
			irreversibility = 2
			signals = append(signals, "requested-irreversible-or-sensitive-operation:"+phrase)
			break
		}
	}
	// "覆盖" is ambiguous in Chinese: test coverage is a normal acceptance
	// requirement, while overwriting existing data or configuration is an
	// irreversible action. Require a destructive target before escalating.
	if irreversibility == 0 && strings.Contains(input, "覆盖") && operationIsRequested(input, "覆盖") && destructiveTargetRequested(input, "覆盖") {
		irreversibility = 2
		signals = append(signals, "requested-irreversible-or-sensitive-operation:覆盖")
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
		"外部服务", "外部 api", "远程仓库", "公开发布", "external api", "external repository", "publish externally", "third-party", "install dependency", "add dependency",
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
			" config", "configuration", "checkpoint", "existing", "original", "content", "output",
			"数据", "数据库", "文件", "目录", "磁盘", "账户", "配置", "内容", "已有", "原有",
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
	// A full-width semicolon is a semantic clause boundary in Chinese. Without
	// it, a later "不要添加依赖" could incorrectly negate an earlier affirmative
	// "联网搜索" request in the same paragraph.
	start := strings.LastIndexAny(input[:actionStart], ".;\n\r\u3002\uff1b") + 1
	end := len(input)
	if next := strings.IndexAny(input[actionEnd:], ".;\n\r\u3002\uff1b"); next >= 0 {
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
