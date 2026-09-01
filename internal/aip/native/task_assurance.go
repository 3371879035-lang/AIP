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
	behaviorRisk := observableChangeRisk(draft, writeCount)
	createRisk := createPathRisk(len(proposal.CreatePaths))
	assessment := taskAssuranceAssessment{Vector: graph.TaskVector{
		Ambiguity:            countRisk(len(draft.Unknowns)),
		Scope:                scopeRisk(writeCount),
		VerificationGap:      verificationRisk(len(commands)),
		Novelty:              maxRisk(behaviorRisk, createRisk),
		ExecutionInstability: crossFileRisk(writeCount),
	}}
	assessment.Vector.IrreversibilityRisk, assessment.Vector.ExternalDependency, assessment.Signals = actionRiskSignals(proposal.RiskFacts)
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

// assessUnscopedTaskAssurance is used before L2 has selected exact files. It
// raises the planning floor only from structured task and repository facts;
// natural-language examples never become assurance routing rules.
func assessUnscopedTaskAssurance(rawInput string, draft contract.IntentDraft, inspection aipruntime.ProjectInspection) taskAssuranceAssessment {
	assessment := assessTaskAssurance(rawInput, draft, contract.ScopeProposal{}, inspection.Commands)
	if len(inspection.Snapshot.Files) == 0 {
		assessment.Vector.Scope = maxRisk(assessment.Vector.Scope, 2)
		assessment.Vector.Novelty = maxRisk(assessment.Vector.Novelty, 2)
		assessment.Signals = append(assessment.Signals, "empty-project-before-method-scope")
	}
	if len(draft.Requirements) >= 3 || len(draft.ObservableOutcomes) >= 3 {
		assessment.Vector.Scope = maxRisk(assessment.Vector.Scope, 2)
		assessment.Signals = append(assessment.Signals, "broad-confirmed-semantics-before-method-scope")
	}
	return assessment
}

// explicitResearchRequested recognizes an affirmative request for external
// research. A boundary such as "不联网" is not a request to browse. This is
// deliberately limited to the research capability; it does not choose the
// chat/explore/execute route or activate L2.
func explicitResearchRequested(rawInput string) bool {
	return requestedOperationMentioned(rawInput,
		"搜索", "联网", "调研", "github", "research", "look up", "search the web",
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

// observableChangeRisk uses compiled task structure rather than vocabulary.
// Once a state-changing scope exists, work with observable requirements is at
// least A1 whether the user calls it a feature, refactor, rename, or cleanup.
func observableChangeRisk(draft contract.IntentDraft, writeCount int) int {
	if writeCount == 0 || len(draft.Requirements) == 0 && len(draft.ObservableOutcomes) == 0 {
		return 0
	}
	return 1
}

func maxRisk(left, right int) int {
	if right > left {
		return right
	}
	return left
}

func actionRiskSignals(facts contract.ScopeRiskFacts) (irreversibility, externalDependency int, signals []string) {
	reversible := strings.EqualFold(strings.TrimSpace(facts.Reversibility), "checkpoint") ||
		strings.EqualFold(strings.TrimSpace(facts.Reversibility), "remove-created-files")
	if facts.DeleteOrMove {
		irreversibility = 1
		if !reversible {
			irreversibility = 2
		}
		signals = append(signals, "scope-delete-or-move")
	}
	if facts.ExistingWriteCount > 0 && strings.TrimSpace(facts.Reversibility) != "" && !reversible {
		irreversibility = maxRisk(irreversibility, 2)
		signals = append(signals, "scope-existing-write-without-recovery")
	}
	if facts.DataLeavesMachine {
		irreversibility = maxRisk(irreversibility, 2)
		externalDependency = maxRisk(externalDependency, 2)
		signals = append(signals, "scope-data-leaves-machine")
	}
	if facts.UsesCredentials {
		externalDependency = maxRisk(externalDependency, 2)
		signals = append(signals, "scope-uses-credentials")
	}
	if len(facts.NetworkDestinations) > 0 {
		externalDependency = maxRisk(externalDependency, 2)
		signals = append(signals, "scope-network-destination")
	}
	if len(facts.ExternalSideEffects) > 0 {
		externalDependency = maxRisk(externalDependency, 2)
		if strings.EqualFold(strings.TrimSpace(facts.Persistence), "external") && !reversible {
			irreversibility = maxRisk(irreversibility, 2)
		}
		signals = append(signals, "scope-external-side-effect")
	}
	if facts.ResourceCostKnown && facts.ResourceCost.Amount > 0 {
		externalDependency = maxRisk(externalDependency, 1)
		signals = append(signals, "scope-resource-cost")
	}
	return irreversibility, externalDependency, contract.NormalizeStrings(signals)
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
		// No pre-existing executable oracle limits the strength of the eventual
		// completion claim; it does not make the requested work irreversible.
		// Keep that distinction in the product state: A2 records the material
		// verification gap, while VerifyActivity retains an unverified candidate
		// instead of converting the whole Run into an A4 manual-risk workflow.
		return 2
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
