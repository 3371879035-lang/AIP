package native

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// Workbench returns a safe, presentation-only snapshot for the active AIP
// run. GraphRunner and SessionStore remain the state authorities; this method
// only reads a fixed set of public artifacts already written by them.
func (c *Coordinator) Workbench() contract.AIPWorkbenchView {
	c.mu.RLock()
	status := c.status
	dir := c.workbenchDir
	c.mu.RUnlock()
	status = normalizeRunStatusAxes(status)

	view := contract.AIPWorkbenchView{
		Status: contract.AIPWorkbenchStatus{
			RunID:             strings.TrimSpace(status.RunID),
			RunState:          string(status.RunState),
			DeliveryState:     string(status.DeliveryState),
			VerificationState: string(status.VerificationState),
			State:             string(status.State),
			Stage:             strings.TrimSpace(status.Stage),
			StopReason:        strings.TrimSpace(status.StopReason),
			NeedsInput:        status.NeedsInput,
			ResumeRequired:    status.RunState == contract.RunStateBlocked,
			ModelCalls:        status.Budget.Calls,
			MaxCalls:          status.Budget.MaxCalls,
			Cost:              status.Budget.Spent,
			CostKnown:         status.Budget.CostKnown,
		},
		Acceptance: []contract.AIPWorkbenchAcceptance{},
		Evidence:   []contract.AIPWorkbenchEvidence{},
		Understanding: contract.AIPWorkbenchUnderstanding{
			Questions: []string{},
		},
		Task: contract.AIPWorkbenchTask{
			Outcomes: []string{},
			NonGoals: []string{},
		},
		Boundary: contract.AIPWorkbenchBoundary{
			Permissions: []string{},
			RiskBounds:  []string{},
		},
		Delivery: contract.AIPWorkbenchDelivery{
			Completed: []string{}, Partial: []string{}, Failed: []string{}, Unknown: []string{}, Risks: []string{}, Evidence: []string{},
		},
	}
	if strings.TrimSpace(status.RunID) == "" && strings.TrimSpace(dir) == "" {
		return view
	}
	view.Available = true
	if strings.TrimSpace(dir) == "" {
		return view
	}

	var understanding contract.L1UnderstandingPublication
	if readWorkbenchArtifact(dir, "l1-understanding.json", &understanding) {
		view.Understanding = contract.AIPWorkbenchUnderstanding{
			Available:            true,
			Interpretation:       boundedWorkbenchText(understanding.Interpretation, 1600),
			Goal:                 boundedWorkbenchText(understanding.Goal, 600),
			ConfirmationRequired: understanding.ConfirmationRequired,
			ConfirmationStatus:   strings.TrimSpace(understanding.ConfirmationStatus),
			Questions:            boundedWorkbenchStrings(understanding.UnresolvedValueQuestions, 6, 360),
		}
	}

	var frozen graph.FrozenTask
	projectRoot := ""
	if readWorkbenchArtifact(dir, "frozen-task.json", &frozen) {
		view.Task = contract.AIPWorkbenchTask{
			Available: true,
			Goal:      boundedWorkbenchText(frozen.Goal, 600),
			Outcomes:  boundedWorkbenchStrings(frozen.ObservableOutcomes, 8, 360),
			NonGoals:  boundedWorkbenchStrings(frozen.NonGoals, 8, 360),
		}
		if !view.Understanding.Available {
			view.Understanding.Goal = view.Task.Goal
		}
		var execution graph.ExecutionContract
		readWorkbenchArtifact(dir, "frozen-execution-contract.json", &execution)
		for _, item := range execution.Acceptance {
			view.Acceptance = append(view.Acceptance, contract.AIPWorkbenchAcceptance{
				ID:          strings.TrimSpace(item.ID),
				Description: boundedWorkbenchText(item.Requirement, 420),
				Expected:    boundedWorkbenchText(item.Expected, 420),
				Kind:        strings.TrimSpace(item.Kind),
			})
		}
	}

	var boundary contract.AuthorityEnvelope
	if readWorkbenchArtifact(dir, "authority-envelope.json", &boundary) {
		projectRoot = boundary.ProjectRoot
		view.Boundary = contract.AIPWorkbenchBoundary{
			Available:   true,
			ReadRoots:   len(boundary.ReadRoots),
			WriteRoots:  len(boundary.WriteRoots),
			CreateRoots: len(boundary.CreateRoots),
			Permissions: boundedWorkbenchStrings(boundary.Permissions, 10, 220),
			RiskBounds:  boundedWorkbenchStrings(boundary.RiskBounds, 8, 220),
		}
	}

	if len(view.Acceptance) == 0 {
		var acceptance contract.AcceptancePlan
		if readWorkbenchArtifact(dir, "acceptance-plan.json", &acceptance) {
			for _, item := range acceptance.Cases {
				view.Acceptance = append(view.Acceptance, contract.AIPWorkbenchAcceptance{
					ID:          strings.TrimSpace(item.ID),
					Description: boundedWorkbenchText(item.Then, 420),
					Kind:        string(item.Kind),
				})
			}
		}
	}

	var method graph.MethodPlan
	if readWorkbenchArtifact(dir, "method-plan.json", &method) {
		steps := make([]string, 0, len(method.WorkPackages))
		for _, item := range method.WorkPackages {
			if goal := boundedWorkbenchText(item.Goal, 360); goal != "" {
				steps = append(steps, goal)
			}
		}
		view.Plan = &contract.AIPWorkbenchPlan{
			Summary: boundedWorkbenchText(method.Reason, 600),
			Steps:   steps,
		}
	}

	seenEvidence := map[string]bool{}
	for _, artifact := range []string{"harness.json", "checker.json"} {
		var publication aipruntime.AttemptEvidencePublication
		if !readWorkbenchArtifact(dir, artifact, &publication) {
			continue
		}
		view.Status.Attempt = maxWorkbenchAttempt(view.Status.Attempt, publication.Attempt)
		appendWorkbenchPublication(&view, publication, projectRoot, seenEvidence)
	}

	var report graph.L1DeliveryReport
	if readWorkbenchArtifact(dir, "l1-delivery-report.json", &report) || readWorkbenchArtifact(dir, "l1-terminal-delivery-report.json", &report) {
		view.Delivery = workbenchDelivery(report)
	}

	return view
}

func readWorkbenchArtifact(dir, name string, target any) bool {
	// This is an intentionally fixed whitelist. Do not turn this into a general
	// artifact reader: the workbench must never become a back door to private
	// transcripts, hidden tests, or arbitrary files under the session directory.
	if !workbenchArtifactNameAllowed(name) {
		return false
	}
	root, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil || root == "" {
		return false
	}
	path := filepath.Join(root, name)
	if filepath.Dir(path) != root {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return false
	}
	return json.Unmarshal(data, target) == nil
}

func workbenchArtifactNameAllowed(name string) bool {
	switch name {
	case "l1-understanding.json", "frozen-task.json", "frozen-execution-contract.json", "authority-envelope.json", "acceptance-plan.json", "method-plan.json", "harness.json", "checker.json", "l1-delivery-report.json", "l1-terminal-delivery-report.json":
		return true
	default:
		return false
	}
}

func appendWorkbenchPublication(view *contract.AIPWorkbenchView, publication aipruntime.AttemptEvidencePublication, projectRoot string, seen map[string]bool) {
	appendEvidence := func(item contract.AIPWorkbenchEvidence) {
		key := item.ID + "\x00" + item.Status + "\x00" + item.Summary
		if seen[key] {
			return
		}
		seen[key] = true
		view.Evidence = append(view.Evidence, item)
	}
	if publication.Attempt > 0 || publication.TechnicalPass || strings.TrimSpace(publication.StopReason) != "" {
		status := "pending"
		switch {
		case publication.TechnicalPass:
			status = "passed"
		case strings.TrimSpace(publication.StopReason) != "":
			status = "failed"
		}
		appendEvidence(contract.AIPWorkbenchEvidence{
			ID:       "harness",
			Category: "harness",
			Summary:  boundedWorkbenchText(firstWorkbenchText(publication.StopReason, "已记录当前运行结果"), 360),
			Status:   status,
		})
	}
	for _, command := range publication.Commands {
		status := "passed"
		if command.TimedOut || command.ExitCode != 0 {
			status = "failed"
		}
		output := joinWorkbenchOutput(command.Stdout, command.Stderr)
		appendEvidence(contract.AIPWorkbenchEvidence{
			ID:       "command:" + strings.TrimSpace(command.ID),
			Category: "command",
			Summary:  "已执行受控验证命令",
			Status:   status,
			ExitCode: command.ExitCode,
			TimedOut: command.TimedOut,
			Output:   boundedWorkbenchText(output, 900),
		})
	}
	if verdict := strings.TrimSpace(publication.CheckerVerdict); verdict != "" {
		status := "failed"
		if strings.EqualFold(verdict, "pass") || strings.EqualFold(verdict, "passed") || strings.EqualFold(verdict, "mechanical-skip") {
			status = "passed"
		}
		appendEvidence(contract.AIPWorkbenchEvidence{ID: "checker", Category: "checker", Summary: boundedWorkbenchText(verdict, 360), Status: status})
	}
	for _, path := range publication.ChangedPaths {
		if safe := workbenchPath(projectRoot, path); safe != "" {
			appendEvidence(contract.AIPWorkbenchEvidence{ID: "change:" + safe, Category: "change", Summary: safe, Status: "recorded"})
		}
	}
}

func workbenchDelivery(report graph.L1DeliveryReport) contract.AIPWorkbenchDelivery {
	view := contract.AIPWorkbenchDelivery{
		Available: true,
		Summary:   boundedWorkbenchText(report.Summary, 1400),
		Risks:     boundedWorkbenchStrings(report.Risks, 8, 360),
		Rollback:  boundedWorkbenchText(report.Rollback, 500),
		Evidence:  boundedWorkbenchStrings(report.EvidenceIDs, 16, 120),
		Completed: []string{}, Partial: []string{}, Failed: []string{}, Unknown: []string{},
	}
	for _, claim := range report.Claims {
		statement := boundedWorkbenchText(claim.Statement, 420)
		if statement == "" {
			continue
		}
		switch claim.Status {
		case graph.ClaimVerified:
			view.Completed = append(view.Completed, statement)
		case graph.ClaimPartial:
			view.Partial = append(view.Partial, statement)
		case graph.ClaimFailed:
			view.Failed = append(view.Failed, statement)
		default:
			view.Unknown = append(view.Unknown, statement)
		}
	}
	return view
}

func workbenchPath(projectRoot, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if filepath.IsAbs(value) {
		root, err := filepath.Abs(strings.TrimSpace(projectRoot))
		if err == nil && root != "" {
			if rel, relErr := filepath.Rel(root, value); relErr == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
				return filepath.ToSlash(rel)
			}
		}
		return "项目内文件"
	}
	clean := filepath.Clean(value)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "项目内文件"
	}
	return filepath.ToSlash(clean)
}

func boundedWorkbenchStrings(values []string, maxItems, maxRunes int) []string {
	items := make([]string, 0, min(len(values), maxItems))
	for _, value := range values {
		if text := boundedWorkbenchText(value, maxRunes); text != "" {
			items = append(items, text)
			if len(items) == maxItems {
				break
			}
		}
	}
	return items
}

func boundedWorkbenchText(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	if maxRunes <= 0 || value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "…"
}

func firstWorkbenchText(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func joinWorkbenchOutput(stdout, stderr string) string {
	parts := make([]string, 0, 2)
	if stdout = strings.TrimSpace(stdout); stdout != "" {
		parts = append(parts, "stdout: "+stdout)
	}
	if stderr = strings.TrimSpace(stderr); stderr != "" {
		parts = append(parts, "stderr: "+stderr)
	}
	return strings.Join(parts, "\n")
}

func maxWorkbenchAttempt(left, right int) int {
	if left > right {
		return left
	}
	return right
}
