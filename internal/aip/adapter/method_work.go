package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/control"
)

type MethodWorkResult struct {
	PackageID   string   `json:"package_id"`
	Summary     string   `json:"summary"`
	Findings    []string `json:"findings"`
	Artifacts   []string `json:"artifacts"`
	EvidenceIDs []string `json:"evidence_ids"`
	StopReason  string   `json:"stop_reason"`
	SessionID   string   `json:"session_id,omitempty"`
	Transcript  string   `json:"-"`
}

type ReasonixMethodWorkRunner struct{ Options ReasonixOptions }

func (r *ReasonixMethodWorkRunner) Run(ctx context.Context, workspaceRoot string, task graph.FrozenTask, item graph.WorkPackage, contextView string) (MethodWorkResult, error) {
	if !item.ReadOnly() {
		return MethodWorkResult{}, errors.New("method work runner accepts read-only packages only")
	}
	if r.Options.Budget != nil {
		if err := r.Options.Budget.StartError(); err != nil {
			return MethodWorkResult{}, err
		}
	}
	role := methodWorkRole(item.Responsibility)
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadPaths: contract.NormalizeStrings(task.ReadPaths), ReadOnly: true, AllowResearch: item.Responsibility == graph.WorkResearch}
	ctrl, err := buildController(ctx, workspaceRoot, r.Options, role, policy, sink)
	if err != nil {
		return MethodWorkResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if err := r.Options.Budget.BeginRoleCall("method-work-"+item.ID, ctrl.SessionPath()); err != nil {
		return MethodWorkResult{}, err
	}
	defer func() { r.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt, err := methodWorkPrompt(task, item, contextView)
	if err != nil {
		return MethodWorkResult{}, err
	}
	if err := r.Options.runAIPMethodWorkTurn(ctx, ctrl, prompt); err != nil {
		_ = r.Options.Budget.AddCallMoney(ctrl.SessionPath(), sink.Money())
		return MethodWorkResult{PackageID: item.ID, SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if err := r.Options.Budget.AddCallMoney(ctrl.SessionPath(), sink.Money()); err != nil {
		return MethodWorkResult{PackageID: item.ID, SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	result, err := parseMethodWorkResult(sink.LastMessage(), item)
	result.SessionID = ctrl.SessionPath()
	result.Transcript = sink.JSONL()
	return result, err
}

func methodWorkRole(responsibility graph.WorkResponsibility) control.AIPRole {
	switch responsibility {
	case graph.WorkCritic:
		return control.AIPRoleCritic
	case graph.WorkResearch:
		return control.AIPRoleReflector
	default:
		return control.AIPRoleAligner
	}
}

func methodWorkPrompt(task graph.FrozenTask, item graph.WorkPackage, contextView string) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Task        graph.FrozenTask  `json:"frozen_task"`
		WorkPackage graph.WorkPackage `json:"work_package"`
		ContextView string            `json:"context_view"`
	}{Task: task, WorkPackage: item, ContextView: strings.TrimSpace(contextView)})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are executing one read-only AIP method work package.
Use only the frozen task, the package-specific context, and permitted read-only
tools. Do not modify files, task semantics, scope, acceptance, permissions,
graph structure, Builder instructions, Harness facts, or success state. Do not
claim verification. Return exactly one JSON object and no prose:
{"package_id":"%s","summary":"bounded result","findings":["finding"],"artifacts":["descriptive artifact name"],"evidence_ids":["one of the package context or verification refs"],"stop_reason":"package-complete|evidence-insufficient|permission-required"}

Package input:
%s`, item.ID, string(payload)), nil
}

func parseMethodWorkResult(raw string, item graph.WorkPackage) (MethodWorkResult, error) {
	var result MethodWorkResult
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &result); err != nil {
		return MethodWorkResult{}, fmt.Errorf("invalid method work JSON: %w", err)
	}
	result.PackageID = strings.TrimSpace(result.PackageID)
	result.Summary = strings.TrimSpace(result.Summary)
	result.Findings = contract.NormalizeStrings(result.Findings)
	result.Artifacts = contract.NormalizeStrings(result.Artifacts)
	result.EvidenceIDs = contract.NormalizeStrings(result.EvidenceIDs)
	result.StopReason = strings.TrimSpace(result.StopReason)
	if result.PackageID != item.ID || result.Summary == "" {
		return MethodWorkResult{}, errors.New("method work result does not match its package")
	}
	switch result.StopReason {
	case "package-complete", "evidence-insufficient", "permission-required":
	default:
		return MethodWorkResult{}, errors.New("method work result has invalid stop reason")
	}
	allowedEvidence := map[string]bool{}
	for _, value := range append(append([]string(nil), item.ContextRefs...), item.VerificationRefs...) {
		allowedEvidence[strings.TrimSpace(value)] = true
	}
	for _, value := range result.EvidenceIDs {
		if !allowedEvidence[value] {
			return MethodWorkResult{}, fmt.Errorf("method work result cited unavailable evidence %q", value)
		}
	}
	return result, nil
}
