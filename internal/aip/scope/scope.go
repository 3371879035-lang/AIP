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

// legacyIsCodeAction is retained only to keep the previous vocabulary visible
// while v0.8 moves routing to ClassifyRoute.
func legacyIsCodeAction(request string) bool {
	lower := strings.ToLower(strings.TrimSpace(request))
	if lower == "" || strings.HasPrefix(lower, "/") {
		return false
	}
	actions := []string{"implement", "fix", "change", "modify", "refactor", "add test", "write code", "edit file", "实现", "修复", "修改", "改代码", "重构", "加测试", "写代码"}
	targets := []string{"code", "file", "function", "class", "module", "test", "bug", "project", "代码", "文件", "函数", "类", "模块", "测试", "项目", "问题"}
	return containsAny(lower, actions) && containsAny(lower, targets)
}

// ClassifyRoute separates direct code changes from broad software ideas. The
// latter must enter intent alignment, but cannot start Builder until outcomes
// and acceptance criteria are concrete.
func ClassifyRoute(request string) RouteDecision {
	lower := strings.ToLower(strings.TrimSpace(request))
	if lower == "" || strings.HasPrefix(lower, "/") {
		return RouteDecision{Kind: RouteChat, Reason: "empty-or-command"}
	}
	explanation := []string{"explain", "summarize", "what does", "why does", "解释", "总结", "为什么", "什么意思", "怎么理解"}
	if startsWithAny(lower, explanation) {
		return RouteDecision{Kind: RouteChat, Reason: "explanation-only"}
	}
	if isExplicitAgentDelegation(lower) {
		return RouteDecision{Kind: RouteChat, Reason: "explicit-agent-delegation"}
	}
	if isInteractionPreferenceStatement(lower) {
		return RouteDecision{Kind: RouteChat, Reason: "interaction-preference"}
	}
	mutation := []string{"fix", "change", "modify", "refactor", "optimize", "add", "implement", "write", "repair", "修复", "修改", "修正", "重构", "优化", "添加", "加", "实现", "编写", "写代码", "处理", "调整"}
	technical := []string{"code", "file", "function", "class", "module", "implementation", "test", "bug", "error", "page", "button", "api", "parser", "save", "speed", "readme", "markdown", "src/", "internal/", ".go", ".py", ".js", ".ts", ".md", "代码", "文件", "函数", "类", "模块", "测试", "报错", "页面", "按钮", "接口", "登录", "保存", "速度", "项目"}
	implicitChineseMutation := strings.Contains(lower, "改成") || strings.Contains(lower, "变成") || (strings.Contains(lower, "把") && strings.Contains(lower, "改"))
	if containsAny(lower, explanation) && !containsAny(lower, mutation) && !implicitChineseMutation && !containsAny(lower, []string{"build me", "create an", "create a", "make me", "develop a", "i want to build"}) {
		return RouteDecision{Kind: RouteChat, Reason: "explanation-only"}
	}
	if (containsAny(lower, mutation) || strings.Contains(lower, "update") || implicitChineseMutation) && (containsAny(lower, technical) || strings.Contains(lower, "_")) {
		return RouteDecision{Kind: RouteExecute, Reason: "explicit-code-action"}
	}
	broadAction := []string{"build me", "create an", "create a", "make me", "develop a", "i want to build", "做一个", "帮我做", "开发一个", "搭建一个", "我想做", "给我做"}
	product := []string{"app", "assistant", "system", "software", "website", "organizer", "platform", "service", "tool", "助手", "系统", "软件", "应用", "网站", "客服", "管理", "平台", "工具", "东西"}
	exploration := []string{"可行性", "可行", "验证", "想法", "方案", "项目想法", "实验设计", "做实验", "先看看", "先讨论", "feasibility", "explore", "research plan", "experiment design", "architecture"}
	explorationTarget := append(append([]string{}, product...), "experiment", "moe", "model", "training", "实验", "模型", "训练", "项目")
	concreteFile := []string{".go", ".py", ".js", ".ts", ".tsx", ".java", ".cs", ".rs", "src/", "src\\"}
	behaviorAuthority := []string{" must ", " must.", "must never", "do not", "only ", "不得", "必须", "只能", "不要"}
	if containsAny(lower, broadAction) && containsAny(lower, concreteFile) && containsAny(" "+lower, behaviorAuthority) {
		return RouteDecision{Kind: RouteExecute, Reason: "concrete-file-and-behavior-contract"}
	}
	// A request can describe a complete, bounded engineering outcome without
	// naming files or a framework. Treat it as execution only when it contains
	// observable behavior or acceptance evidence; broad product ideas remain
	// read-only exploration.
	concreteProductBehavior := []string{
		"offline", "no network", "downloads", "download folder", "pdf",
		"不联网", "离线", "不能联网", "下载目录", "下载文件夹", "存到 downloads",
		"forward", "loss", "gradient", "checkpoint", "参数更新", "参数变化", "梯度", "损失", "重载",
	}
	if containsAny(lower, broadAction) && containsAny(lower, product) && containsAny(lower, concreteProductBehavior) {
		return RouteDecision{Kind: RouteExecute, Reason: "concrete-product-outcome"}
	}
	greenfield := []string{"from scratch", "new experiment", "new local", "从零", "从头", "新建", "新目录", "新实验"}
	if containsAny(lower, greenfield) && containsAny(lower, explorationTarget) && containsAny(lower, concreteProductBehavior) {
		return RouteDecision{Kind: RouteExecute, Reason: "concrete-greenfield-experiment"}
	}
	runtimeAction := []string{"run", "start", "launch", "运行", "启动", "跑起来", "完成"}
	runtimeTarget := []string{"probe", "service", "test", "acceptance", "experiment", "training", "project", "依赖", "测试", "验收", "实验", "训练", "项目", "服务", "探针"}
	if containsAny(lower, runtimeAction) && containsAny(lower, runtimeTarget) {
		return RouteDecision{Kind: RouteExecute, Reason: "concrete-runtime-request"}
	}
	if containsAny(lower, broadAction) && (containsAny(lower, product) || strings.Contains(lower, "helper")) {
		return RouteDecision{Kind: RouteExplore, Reason: "broad-software-request"}
	}
	if containsAny(lower, exploration) && containsAny(lower, explorationTarget) {
		return RouteDecision{Kind: RouteExplore, Reason: "software-or-research-exploration"}
	}
	// A vague performance report is programming work, but it is not yet an
	// implementation instruction. Route it to AIP's read-only exploration so
	// L1 can ask one discriminating value question instead of guessing which
	// subsystem to change or silently dropping back to general chat.
	performance := []string{"performance", "slow", "lag", "latency", "性能", "卡", "慢", "响应慢"}
	performanceInquiry := []string{"look", "investigate", "diagnose", "help", "看看", "定位", "分析", "帮我", "问题"}
	if containsAny(lower, performance) && containsAny(lower, performanceInquiry) {
		return RouteDecision{Kind: RouteExplore, Reason: "vague-performance-exploration"}
	}
	return RouteDecision{Kind: RouteChat, Reason: "no-programming-action"}
}

func isExplicitAgentDelegation(request string) bool {
	agents := []string{"task subagent", "task sub-agent", "task agent", "subagent", "sub-agent", "子代理", "子智能体"}
	delegation := []string{"use ", "ask ", "delegate ", "hand this to", "have ", "let ", "run ", "使用", "交给", "让"}
	return containsAny(request, agents) && containsAny(request, delegation)
}

// isInteractionPreferenceStatement recognizes a user changing how the agent
// communicates, rather than asking it to change the project. It must run
// before broad runtime language such as “完成内容” is interpreted as a request
// to execute code.
func isInteractionPreferenceStatement(request string) bool {
	longTerm := []string{"以后", "之后", "从今以后", "项目习惯", "长期"}
	interaction := []string{
		"一次问", "别连续问", "不要一次问", "先说完成", "先给完成", "技术细节放后", "技术说明", "交付", "解释方式", "回答方式",
		"one question", "how you explain", "delivery format", "interaction preference",
	}
	return containsAny(request, longTerm) && containsAny(request, interaction)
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
