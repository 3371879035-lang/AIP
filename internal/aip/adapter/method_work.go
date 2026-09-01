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

var (
	// ErrMethodWorkFormat is safe for one constrained repair: the Host keeps
	// the same role, scope, evidence allow-list, and time bound.
	ErrMethodWorkFormat = errors.New("method work output format is invalid")
	// ErrMethodWorkEvidence is also repairable only by removing or replacing a
	// citation with one already visible in the package's public ContextView.
	ErrMethodWorkEvidence = errors.New("method work cited unavailable evidence")
)

type ReasonixMethodWorkRunner struct{ Options ReasonixOptions }

func (r *ReasonixMethodWorkRunner) Run(ctx context.Context, workspaceRoot string, task graph.FrozenTask, readPaths []string, item graph.WorkPackage, contextView string) (MethodWorkResult, error) {
	if !item.ReadOnly() {
		return MethodWorkResult{}, errors.New("method work runner accepts read-only packages only")
	}
	if r.Options.Budget != nil {
		if err := r.Options.Budget.StartError(); err != nil {
			return MethodWorkResult{}, err
		}
	}
	prompt, err := methodWorkPrompt(task, item, contextView)
	if err != nil {
		return MethodWorkResult{}, err
	}
	result, runErr := runStructuredRoleWithReceipt(ctx, structuredRoleCall[MethodWorkResult]{
		Options:       r.Options,
		Workspace:     workspaceRoot,
		Role:          methodWorkRole(item.Responsibility),
		Label:         "method-work-" + item.ID,
		RepairLabel:   "method-work-" + item.ID + "-format-repair",
		ContractName:  "method work package",
		Prompt:        prompt,
		ReadPaths:     contract.NormalizeStrings(readPaths),
		AllowResearch: item.Responsibility == graph.WorkResearch,
		Timeout:       defaultAIPMethodWorkCallTimeout,
		Parse: func(raw string) (MethodWorkResult, error) {
			return parseMethodWorkResult(raw, item)
		},
		ShouldRepair: func(err error) bool {
			return errors.Is(err, ErrMethodWorkFormat) || errors.Is(err, ErrMethodWorkEvidence)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return methodWorkFormatRepairPrompt(item, raw, parseErr)
		},
	})
	if runErr != nil {
		return MethodWorkResult{PackageID: item.ID, SessionID: result.SessionID, Transcript: result.Transcript}, runErr
	}
	value := result.Value
	value.SessionID = result.SessionID
	value.Transcript = result.Transcript
	return value, nil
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
claim verification. Context_view may include published_method_evidence from
completed dependency packages. Treat those typed records as the permitted facts
for their dependencies, not as filesystem paths; do not try to read a similarly
named artifact unless that artifact is separately listed in your approved read
paths. Return exactly one JSON object and no prose:
{"package_id":"%s","summary":"bounded result","findings":["finding"],"artifacts":["descriptive artifact name"],"evidence_ids":["one of the package context or verification refs"],"stop_reason":"package-complete|evidence-insufficient|permission-required"}

Package input:
%s`, item.ID, string(payload)), nil
}

func methodWorkFormatRepairPrompt(item graph.WorkPackage, raw string, parseErr error) (string, error) {
	allowedEvidence := contract.NormalizeStrings(append(append([]string{}, item.ContextRefs...), item.VerificationRefs...))
	payload, err := contract.CanonicalJSON(struct {
		PackageID       string   `json:"package_id"`
		AllowedEvidence []string `json:"allowed_evidence_ids"`
		ParseError      string   `json:"parse_error"`
		InvalidOutput   string   `json:"invalid_output"`
	}{
		PackageID: item.ID, AllowedEvidence: allowedEvidence,
		ParseError: parseErr.Error(), InvalidOutput: raw,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`Reformat the prior response for the same read-only AIP method work package.
Do not call tools, add facts, change the package, or invent evidence. Return
exactly one JSON object and no prose. Keep only evidence_ids from the supplied
allowed list; remove a citation if no allowed evidence supports it.

Required JSON shape:
{"package_id":"%s","summary":"bounded result","findings":["finding"],"artifacts":["descriptive artifact name"],"evidence_ids":["allowed evidence id"],"stop_reason":"package-complete|evidence-insufficient|permission-required"}

Repair input:
%s`, item.ID, string(payload)), nil
}

func parseMethodWorkResult(raw string, item graph.WorkPackage) (MethodWorkResult, error) {
	var result MethodWorkResult
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &result); err != nil {
		return MethodWorkResult{}, fmt.Errorf("%w: invalid JSON: %v", ErrMethodWorkFormat, err)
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
		return MethodWorkResult{}, fmt.Errorf("%w: invalid stop reason", ErrMethodWorkFormat)
	}
	allowedEvidence := map[string]bool{}
	for _, value := range append(append([]string(nil), item.ContextRefs...), item.VerificationRefs...) {
		allowedEvidence[strings.TrimSpace(value)] = true
	}
	for _, value := range result.EvidenceIDs {
		if !allowedEvidence[value] {
			return MethodWorkResult{}, fmt.Errorf("%w %q", ErrMethodWorkEvidence, value)
		}
	}
	return result, nil
}
