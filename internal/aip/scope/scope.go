// Package scope derives a bounded write authority from trusted project evidence.
package scope

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

var ErrScopeExpansionRequired = errors.New("scope expansion required")

type TrustedCommand struct {
	ID      string
	Command string
}

type TrustedContract struct {
	ProjectRoot    string
	SnapshotSHA256 string
	ReadPaths      []string
	WritePaths     []string
	CreatePaths    []string
	Commands       []TrustedCommand
	ProtectedPaths []string
}

type Candidate struct {
	ID             string
	ReadPaths      []string
	WritePaths     []string
	CreatePaths    []string
	CommandIDs     []string
	EvidenceRefs   []string
	DeletesOrMoves bool
	NetworkPublish bool
	Migration      bool
	TouchesSecrets bool
}

func Propose(trusted TrustedContract, candidate Candidate) (contract.ScopeProposal, error) {
	root, err := filepath.Abs(strings.TrimSpace(trusted.ProjectRoot))
	if err != nil || root == "" {
		return contract.ScopeProposal{}, fmt.Errorf("invalid project root: %w", err)
	}
	proposal := contract.ScopeProposal{
		Version:        contract.Version,
		ID:             strings.TrimSpace(candidate.ID),
		ProjectRoot:    filepath.Clean(root),
		SnapshotSHA256: strings.TrimSpace(trusted.SnapshotSHA256),
		EvidenceRefs:   contract.NormalizeStrings(candidate.EvidenceRefs),
	}
	proposal.ReadPaths, err = authorizedPaths(root, candidate.ReadPaths, trusted.ReadPaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.WritePaths, err = authorizedPaths(root, candidate.WritePaths, trusted.WritePaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.CreatePaths, err = authorizedPaths(root, candidate.CreatePaths, trusted.CreatePaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.CommandIDs, err = authorizedCommands(candidate.CommandIDs, trusted.Commands)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.Risk, proposal.BlockedReasons = classifyRisk(proposal, trusted, candidate)
	return contract.NormalizeScope(proposal), nil
}

func Approve(proposal contract.ScopeProposal, approvedBy, nonce string) (contract.ScopeApproval, error) {
	if proposal.Risk == contract.ScopeHigh || len(proposal.BlockedReasons) > 0 {
		return contract.ScopeApproval{}, fmt.Errorf("high-risk scope is blocked: %s", strings.Join(proposal.BlockedReasons, "; "))
	}
	hash, err := contract.SHA256(contract.NormalizeScope(proposal))
	if err != nil {
		return contract.ScopeApproval{}, err
	}
	return contract.ScopeApproval{
		Version:        contract.Version,
		ProposalSHA256: hash,
		SnapshotSHA256: proposal.SnapshotSHA256,
		Approved:       true,
		ApprovedBy:     strings.TrimSpace(approvedBy),
		ApprovalNonce:  strings.TrimSpace(nonce),
	}, nil
}

func ValidateApproval(proposal contract.ScopeProposal, approval contract.ScopeApproval, currentSnapshot string) error {
	hash, err := contract.SHA256(contract.NormalizeScope(proposal))
	if err != nil {
		return err
	}
	if !approval.Approved || hash != approval.ProposalSHA256 {
		return errors.New("scope approval does not match proposal")
	}
	if proposal.SnapshotSHA256 != currentSnapshot || approval.SnapshotSHA256 != currentSnapshot {
		return errors.New("scope approval is stale because the project snapshot changed")
	}
	return nil
}

type RouteKind string

const (
	RouteChat    RouteKind = "chat"
	RouteExplore RouteKind = "explore"
	RouteExecute RouteKind = "execute"

	// RouteProgramming and RouteAmbiguousProgramming are retained as source
	// compatibility aliases for historical receipts and older callers. New
	// runtime code speaks in the user-facing chat / explore / execute model.
	RouteProgramming          RouteKind = RouteExecute
	RouteAmbiguousProgramming RouteKind = RouteExplore
)

type RouteDecision struct {
	Kind   RouteKind `json:"kind"`
	Reason string    `json:"reason"`
}

// ClassifyRoute performs a deliberately small, safety-first admission triage.
// It identifies only high-confidence chat and execution facts. Everything else
// that plausibly concerns a project becomes read-only exploration, where L1 can
// make the user's intent visible instead of a phrase table pretending to know it.
func ClassifyRoute(request string) RouteDecision {
	lower := strings.ToLower(strings.TrimSpace(request))
	if lower == "" || strings.HasPrefix(lower, "/") {
		return RouteDecision{Kind: RouteChat, Reason: "empty-or-command"}
	}
	if isConversationQuestion(lower) {
		return RouteDecision{Kind: RouteChat, Reason: "explanation-only"}
	}
	if isExplicitAgentDelegation(lower) {
		return RouteDecision{Kind: RouteChat, Reason: "explicit-agent-delegation"}
	}
	if hasExecutionEvidence(lower) {
		return RouteDecision{Kind: RouteExecute, Reason: "concrete-engineering-evidence"}
	}
	if hasEngineeringAction(lower) && hasEngineeringSubject(lower) {
		return RouteDecision{Kind: RouteExecute, Reason: "explicit-engineering-action"}
	}
	if hasBuildIntent(lower) && hasBoundedOutcome(lower) {
		return RouteDecision{Kind: RouteExecute, Reason: "bounded-greenfield-outcome"}
	}
	if hasEngineeringAction(lower) && hasProjectContext(lower) && hasBoundedOutcome(lower) {
		return RouteDecision{Kind: RouteExecute, Reason: "bounded-project-operation"}
	}
	preference := isInteractionPreferenceStatement(lower)
	if preference && !hasEngineeringSubject(lower) && !hasBuildIntent(lower) && !hasResearchIntent(lower) {
		return RouteDecision{Kind: RouteChat, Reason: "interaction-preference"}
	}
	if hasEngineeringSubject(lower) || hasBuildIntent(lower) || hasResearchIntent(lower) {
		return RouteDecision{Kind: RouteExplore, Reason: "needs-intent-exploration"}
	}
	if preference {
		return RouteDecision{Kind: RouteChat, Reason: "interaction-preference"}
	}
	if hasProjectContext(lower) {
		return RouteDecision{Kind: RouteExplore, Reason: "project-context-needs-exploration"}
	}
	return RouteDecision{Kind: RouteChat, Reason: "conversation-without-task-facts"}
}

func isConversationQuestion(value string) bool {
	return startsWithAny(value, []string{"explain", "summarize", "what does", "why does", "解释", "总结", "为什么", "什么意思", "怎么理解"})
}

func hasEngineeringAction(value string) bool {
	return containsAny(value, []string{"fix", "change", "modify", "refactor", "optimize", "add", "implement", "write", "repair", "update", "run", "start", "launch", "修复", "修改", "修正", "重构", "优化", "添加", "加", "实现", "编写", "写代码", "处理", "调整", "启动", "运行", "跑", "完成", "改成", "变成"})
}

func hasProjectContext(value string) bool {
	return containsAny(value, []string{"project", "repository", "workspace", "repo", "项目", "仓库", "工程"})
}

func hasEngineeringSubject(value string) bool {
	return containsAny(value, []string{"code", "file", "function", "class", "module", "test", "bug", "error", "api", "page", "button", "代码", "文件", "函数", "类", "模块", "测试", "报错", "接口", "页面", "按钮", "登录", "保存", "速度", "性能", "训练", "实验", "模型", "服务", "依赖"})
}

func hasExecutionEvidence(value string) bool {
	return strings.Contains(value, "_") || containsAny(value, []string{"src/", "src\\", "internal/", "readme", ".go", ".py", ".js", ".ts", ".tsx", ".java", ".cs", ".rs", ".md", "stack trace", "traceback", "panic:", "错误:", "->"})
}

func hasBuildIntent(value string) bool {
	return containsAny(value, []string{"build", "create", "make", "develop", "need", "从零", "从头", "新建", "做一个", "做个", "开发", "搭建", "设计", "实现", "需要"})
}

func hasBoundedOutcome(value string) bool {
	constraints := []string{"must", "must not", "only", "without", "no network", "shall", "不得", "必须", "只能", "不能", "不允许", "需要", "验收"}
	observableResults := []string{"save", "output", "generate", "return", "export", "reload", "保存", "输出", "生成", "返回", "导出", "重载", "更新"}
	return containsAny(value, constraints) || containsAny(value, observableResults)
}

func hasResearchIntent(value string) bool {
	return containsAny(value, []string{"feasibility", "research", "experiment", "training", "可行", "验证", "想法", "方案", "调研", "实验", "训练", "研究"})
}

func isExplicitAgentDelegation(request string) bool {
	agents := []string{"task subagent", "task sub-agent", "task agent", "subagent", "sub-agent", "子代理", "子智能体"}
	delegation := []string{"use ", "ask ", "delegate ", "hand this to", "have ", "let ", "run ", "使用", "交给", "让"}
	return containsAny(request, agents) && containsAny(request, delegation)
}

// isInteractionPreferenceStatement recognizes meta-instructions by combining
// a time/scope marker with communication vocabulary. These are semantic
// categories rather than memorized scenario sentences, and they never affect
// the technical task contract.
func isInteractionPreferenceStatement(request string) bool {
	scopeMarkers := []string{"this time", "next time", "from now", "always", "preference", "这次", "下次", "以后", "之后", "从今", "总是", "习惯", "偏好"}
	communication := []string{
		"answer", "response", "explain", "explanation", "question", "summary", "concise", "detail", "delivery",
		"回答", "回复", "解释", "说明", "提问", "问题", "摘要", "简洁", "详细", "细节", "结果", "交付",
	}
	return containsAny(request, scopeMarkers) && containsAny(request, communication)
}

func startsWithAny(value string, candidates []string) bool {
	value = strings.TrimSpace(value)
	for _, candidate := range candidates {
		if strings.HasPrefix(value, candidate) {
			return true
		}
	}
	return false
}

func IsCodeAction(request string) bool {
	return ClassifyRoute(request).Kind != RouteChat
}

func authorizedPaths(root string, requested, allowed []string) ([]string, error) {
	allow := make(map[string]struct{}, len(allowed))
	for _, value := range allowed {
		path, err := normalizeRelative(root, value)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted path %q: %w", value, err)
		}
		allow[path] = struct{}{}
	}
	result := make([]string, 0, len(requested))
	for _, value := range requested {
		path, err := normalizeRelative(root, value)
		if err != nil {
			return nil, err
		}
		if _, ok := allow[path]; !ok {
			return nil, fmt.Errorf("%w: path %q is not in the trusted scope", ErrScopeExpansionRequired, path)
		}
		result = append(result, path)
	}
	return contract.NormalizeStrings(result), nil
}

func normalizeRelative(root, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || filepath.IsAbs(value) {
		return "", fmt.Errorf("path must be a non-empty project-relative path: %q", value)
	}
	clean := filepath.Clean(value)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes project root: %q", value)
	}
	abs := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes project root: %q", value)
	}
	return filepath.ToSlash(rel), nil
}

func authorizedCommands(requested []string, allowed []TrustedCommand) ([]string, error) {
	allow := make(map[string]struct{}, len(allowed))
	for _, command := range allowed {
		allow[strings.TrimSpace(command.ID)] = struct{}{}
	}
	for _, id := range requested {
		if _, ok := allow[strings.TrimSpace(id)]; !ok {
			return nil, fmt.Errorf("%w: command %q is not trusted", ErrScopeExpansionRequired, id)
		}
	}
	return contract.NormalizeStrings(requested), nil
}

func classifyRisk(proposal contract.ScopeProposal, trusted TrustedContract, candidate Candidate) (contract.ScopeRisk, []string) {
	var blocked []string
	changed := append(append([]string{}, proposal.WritePaths...), proposal.CreatePaths...)
	if candidate.DeletesOrMoves {
		blocked = append(blocked, "delete_or_move")
	}
	if candidate.NetworkPublish {
		blocked = append(blocked, "network_publish")
	}
	if candidate.Migration {
		blocked = append(blocked, "migration")
	}
	if candidate.TouchesSecrets {
		blocked = append(blocked, "secrets")
	}
	for _, path := range changed {
		lower := strings.ToLower(filepath.Base(path))
		if isDependencyManifest(lower) {
			blocked = append(blocked, "dependency_manifest:"+path)
		}
		for _, protected := range trusted.ProtectedPaths {
			p := filepath.ToSlash(filepath.Clean(protected))
			if path == p || strings.HasPrefix(path, strings.TrimSuffix(p, "/")+"/") {
				blocked = append(blocked, "protected_path:"+path)
			}
		}
	}
	if len(changed) > 8 {
		blocked = append(blocked, "more_than_8_write_paths")
	}
	blocked = contract.NormalizeStrings(blocked)
	if len(blocked) > 0 {
		return contract.ScopeHigh, blocked
	}
	if len(changed) > 3 || len(proposal.CreatePaths) > 0 {
		return contract.ScopeMedium, nil
	}
	return contract.ScopeLow, nil
}

func isDependencyManifest(base string) bool {
	switch base {
	case "go.mod", "go.sum", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "requirements.txt", "pyproject.toml", "cargo.toml", "cargo.lock":
		return true
	default:
		return false
	}
}

func containsAny(value string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

func SortedCommandIDs(commands []TrustedCommand) []string {
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		ids = append(ids, strings.TrimSpace(command.ID))
	}
	sort.Strings(ids)
	return ids
}
