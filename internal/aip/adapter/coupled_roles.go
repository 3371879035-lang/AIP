package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	"reasonix/internal/control"
)

// ReasonixOutcomeCritic and ReasonixL1Arbiter use the same resolved Reasonix
// model as L2 planning and L3 work, but each creates a fresh controller
// session. Only structured publications cross those responsibility borders.
type ReasonixOutcomeCritic struct{ Options ReasonixOptions }
type ReasonixL2Replanner struct{ Options ReasonixOptions }
type ReasonixOutcomeResearcher struct{ Options ReasonixOptions }
type ReasonixL1Arbiter struct{ Options ReasonixOptions }
type ReasonixL1DeliveryReporter struct {
	Options ReasonixOptions
	Context graph.L1DeliveryContext
}

// OutcomeResearchResult is the public, attributed result of one bounded
// recovery-research node. Its transcript remains in the isolated controller
// session and is never passed to Builder or Checker.
type OutcomeResearchResult struct {
	Report    reflection.Report
	SessionID string
}

func (p *ReasonixOutcomeResearcher) Research(ctx context.Context, workspace string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, l1Context string) (OutcomeResearchResult, error) {
	payload, err := contract.CanonicalJSON(struct {
		Publication graph.L3OutcomePublication `json:"publication"`
		Critic      graph.L2CriticRecord       `json:"l2_critic"`
		L1Context   string                     `json:"l1_context"`
	}{publication, critic, l1Context})
	if err != nil {
		return OutcomeResearchResult{}, err
	}
	reflector := ReasonixReflector{Options: p.Options}
	result, err := reflector.PreReflect(ctx, "AIP L1 requested one bounded recovery research pass. Research only the unresolved technical question represented by these published facts. Do not modify the frozen task, scope, acceptance, permissions, commands, or success status. Findings are advisory to L2 and must cite actual read-only network sources.\n"+string(payload), workspace, nil, reflection.ResearchTrigger{Required: true, Reasons: []string{"l1-recovery-research"}})
	if err != nil {
		return OutcomeResearchResult{SessionID: result.SessionID}, err
	}
	return OutcomeResearchResult{Report: result.Report, SessionID: result.SessionID}, nil
}

type outcomeCriticCandidate struct {
	Findings       []string                        `json:"findings"`
	Alternatives   []string                        `json:"alternatives"`
	Recommendation string                          `json:"recommendation"`
	EvidenceIDs    []string                        `json:"evidence_ids"`
	Assessment     graph.FailureEvidenceAssessment `json:"failure_evidence_assessment"`
}

func (p *ReasonixOutcomeCritic) Review(ctx context.Context, workspace string, publication graph.L3OutcomePublication, contextView string) (graph.L2CriticRecord, string, error) {
	prompt, err := outcomeCriticPrompt(publication, contextView, "", "")
	if err != nil {
		return graph.L2CriticRecord{}, "", err
	}
	candidate, session, err := runStructuredRole(ctx, structuredRoleCall[outcomeCriticCandidate]{
		Options: p.Options, Workspace: workspace, Role: control.AIPRoleCritic,
		Label: "l2-outcome-critic", RepairLabel: "l2-outcome-critic-format-repair", ContractName: "L2 outcome critic",
		Prompt: prompt, ReadPaths: publication.ProjectPaths,
		Parse: func(raw string) (outcomeCriticCandidate, error) { return parseOutcomeCriticCandidate(raw, publication) },
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return outcomeCriticPrompt(publication, contextView, raw, parseErr.Error())
		},
		RepairFallback: func(initialErr, repairedErr error) (outcomeCriticCandidate, error) {
			record := fallbackOutcomeCriticRecord(publication, fmt.Errorf("initial contract: %v; repaired contract: %w", initialErr, repairedErr))
			assessment := graph.FallbackFailureEvidenceAssessment(publication, record.Recommendation)
			return outcomeCriticCandidate{
				Findings: record.Findings, Alternatives: record.Alternatives, Recommendation: record.Recommendation,
				EvidenceIDs: record.EvidenceIDs, Assessment: *assessment,
			}, nil
		},
	})
	if err != nil {
		return graph.L2CriticRecord{}, session, err
	}
	assessment := candidate.Assessment
	assessment.CompetingExplanations = contract.NormalizeStrings(assessment.CompetingExplanations)
	assessment.MissingDiscriminatingEvidence = contract.NormalizeStrings(assessment.MissingDiscriminatingEvidence)
	assessment.EvidenceIDs = contract.NormalizeStrings(assessment.EvidenceIDs)
	return graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication),
		Targets:         []string{"l3_execution", "l2_decomposition"},
		Findings:        contract.NormalizeStrings(candidate.Findings),
		Alternatives:    contract.NormalizeStrings(candidate.Alternatives),
		Recommendation:  candidate.Recommendation,
		EvidenceIDs:     contract.NormalizeStrings(candidate.EvidenceIDs),
		Assessment:      &assessment,
	}, session, nil
}

// fallbackOutcomeCriticRecord preserves progress when a model completed both
// critic calls but could not satisfy the JSON contract. It is deliberately
// conservative: it never declares success, changes evidence, or bypasses L1.
func fallbackOutcomeCriticRecord(publication graph.L3OutcomePublication, contractErr error) graph.L2CriticRecord {
	recommendation := "retry_l3"
	assessment := graph.FallbackFailureEvidenceAssessment(publication, recommendation)
	recommendation = assessment.RecommendedAction
	if publication.StopReason == "harness-verified" && publication.TechnicalPass && publication.ScopeValid {
		assessment = graph.FallbackFailureEvidenceAssessment(publication, "continue_checker")
		recommendation = assessment.RecommendedAction
	}
	finding := "Host contract fallback: L2 Outcome Critic returned invalid structured output after one repair; preserve the published facts and let L1 arbitrate a bounded continuation."
	if contractErr != nil {
		finding += " Contract error: " + strings.TrimSpace(contractErr.Error())
	}
	return graph.L2CriticRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication),
		Targets:         []string{"l3_execution", "l2_decomposition"},
		Findings:        []string{finding},
		Alternatives:    []string{"L1 may stop or select another allowed recovery branch when retrying is unsafe or no longer useful."},
		Recommendation:  recommendation,
		EvidenceIDs:     contract.NormalizeStrings(publication.EvidenceIDs),
		Assessment:      assessment,
	}
}

func outcomeCriticPrompt(publication graph.L3OutcomePublication, contextView, invalidOutput, parseError string) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Publication        graph.L3OutcomePublication `json:"publication"`
		Context            string                     `json:"context_view"`
		AllowedEvidenceIDs []string                   `json:"allowed_evidence_ids"`
		InvalidOutput      string                     `json:"invalid_output,omitempty"`
		ParseError         string                     `json:"parse_error,omitempty"`
	}{publication, contextView, contract.NormalizeStrings(publication.EvidenceIDs), invalidOutput, parseError})
	if err != nil {
		return "", err
	}
	mode := "Review"
	if invalidOutput != "" || parseError != "" {
		mode = "Contract repair: preserve the evidence-bound diagnosis and bounded recommendation from invalid_output, but repair the JSON and citations"
	}
	return fmt.Sprintf(`You are AIP L2 Outcome Critic. %s the structured L3 outcome, bounded canonical diff, L2 method context, and shared role memory. You may use read-only project tools only for project_paths when the diff or diagnostics require surrounding code. Critique both the observed L3 execution result and whether the L2 decomposition was sufficient. First distinguish an implementation defect from runtime-path, dependency, platform, acceptance, user-value, or unresolved failure. Do not read hidden tests or Builder reasoning. Do not modify frozen task, scope, acceptance, permissions, commands, or success state. If the public evidence cannot distinguish the cause and a Host-only reconstruction of the checkpoint, lifecycle, mounts, and captured command streams could help, choose inspect_runtime. inspect_runtime cannot modify code and does not consume a Builder attempt. Do not use retry_l3 or replan_l2 unless the assessment says a code change is required. For evidence_ids, copy only exact values from allowed_evidence_ids; never cite a command id, diagnostic, finding, critic text, or invented label as an Evidence ID. Return one JSON object only:
{"findings":["short evidence-bound finding"],"alternatives":["optional bounded alternative"],"recommendation":"retry_l3|replan_l2|research|ask_user|meta_critic|inspect_runtime|stop|continue_checker","failure_evidence_assessment":{"failure_class":"implementation|runtime-path|dependency|platform|acceptance|user-value|unknown","evidence_sufficient":false,"competing_explanations":["short competing explanation"],"missing_discriminating_evidence":["what safe evidence would distinguish them"],"recommended_action":"same value as recommendation","code_change_required":false,"evidence_ids":["exact allowed evidence id"]},"evidence_ids":["exact allowed evidence id"]}
%s`, mode, string(payload)), nil
}

func parseOutcomeCriticCandidate(raw string, publication graph.L3OutcomePublication) (outcomeCriticCandidate, error) {
	var candidate outcomeCriticCandidate
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &candidate); err != nil {
		return outcomeCriticCandidate{}, fmt.Errorf("invalid L2 outcome critic JSON: %w", err)
	}
	if !graph.ValidArbitrationDecision(candidate.Recommendation) {
		return outcomeCriticCandidate{}, fmt.Errorf("invalid L2 recommendation %q", candidate.Recommendation)
	}
	if !subset(candidate.EvidenceIDs, publication.EvidenceIDs) {
		return outcomeCriticCandidate{}, fmt.Errorf("L2 critic referenced unavailable evidence")
	}
	if candidate.Assessment.RecommendedAction != candidate.Recommendation {
		return outcomeCriticCandidate{}, fmt.Errorf("L2 recommendation and failure assessment action differ")
	}
	if !subset(candidate.Assessment.EvidenceIDs, publication.EvidenceIDs) {
		return outcomeCriticCandidate{}, fmt.Errorf("L2 failure assessment referenced unavailable evidence")
	}
	if err := graph.ValidateFailureEvidenceAssessment(candidate.Assessment, publication.EvidenceIDs); err != nil {
		return outcomeCriticCandidate{}, err
	}
	return candidate, nil
}

type l1ArbitrationCandidate struct {
	Decision    string   `json:"decision"`
	Reason      string   `json:"reason"`
	EvidenceIDs []string `json:"evidence_ids"`
	Context     string   `json:"l3_advisory_context"`
}

type l2ReplanCandidate struct {
	Action       string   `json:"action"`
	Reason       string   `json:"reason"`
	Instructions string   `json:"l3_advisory_context"`
	EvidenceIDs  []string `json:"evidence_ids"`
}

func (p *ReasonixL2Replanner) Replan(ctx context.Context, workspace string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, arbitration graph.L1ArbitrationRecord, contextView string) (graph.L2ReplanRecord, string, error) {
	prompt, err := l2ReplanPrompt(publication, critic, arbitration, contextView, "", "")
	if err != nil {
		return graph.L2ReplanRecord{}, "", err
	}
	return runStructuredRole(ctx, structuredRoleCall[graph.L2ReplanRecord]{
		Options: p.Options, Workspace: workspace, Role: control.AIPRolePlanner,
		Label: "l2-replan", RepairLabel: "l2-replan-contract-repair", ContractName: "L2 replan",
		Prompt: prompt, ReadPaths: publication.ProjectPaths,
		Parse: func(raw string) (graph.L2ReplanRecord, error) {
			return parseL2ReplanRecord(raw, publication, critic, arbitration)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return l2ReplanPrompt(publication, critic, arbitration, contextView, raw, parseErr.Error())
		},
	})
}

func l2ReplanPrompt(publication graph.L3OutcomePublication, critic graph.L2CriticRecord, arbitration graph.L1ArbitrationRecord, contextView, invalidOutput, parseError string) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Publication        graph.L3OutcomePublication `json:"publication"`
		Critic             graph.L2CriticRecord       `json:"l2_critic"`
		Arbitration        graph.L1ArbitrationRecord  `json:"l1_arbitration"`
		Context            string                     `json:"context_view"`
		AllowedEvidenceIDs []string                   `json:"allowed_evidence_ids"`
		InvalidOutput      string                     `json:"invalid_output,omitempty"`
		ParseError         string                     `json:"parse_error,omitempty"`
	}{publication, critic, arbitration, contextView, contract.NormalizeStrings(publication.EvidenceIDs), invalidOutput, parseError})
	if err != nil {
		return "", err
	}
	mode := "Produce"
	if invalidOutput != "" || parseError != "" {
		mode = "Repair invalid_output into"
	}
	return fmt.Sprintf(`You are AIP L2 replanning after L1 selected replan_l2. %s one bounded recovery decision from the published Harness outcome, L2 Critic, L1 arbitration, and your fresh L2 context. Do not read Builder reasoning or hidden tests. Do not change the frozen task, scope, acceptance, permissions, commands, success criteria, or graph. Choose retry_l3 only when L3 can legally act on the advisory instructions. Choose inspect_runtime when the L2 Critic identified an unresolved non-code evidence gap; it causes a Host-only, read-only inspection and does not consume a Builder attempt. If the defect is in frozen acceptance or another authority L3 cannot modify, choose stop and explain that a new revision is required. Choose research only for a missing external fact, and ask_user only for a genuine value decision. Evidence IDs must be copied exactly from allowed_evidence_ids. Return one JSON object only:
{"action":"retry_l3|inspect_runtime|research|ask_user|stop","reason":"short evidence-bound reason","l3_advisory_context":"bounded executable guidance or empty","evidence_ids":["exact allowed evidence id"]}
%s`, mode, string(payload)), nil
}

func parseL2ReplanRecord(raw string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, arbitration graph.L1ArbitrationRecord) (graph.L2ReplanRecord, error) {
	var candidate l2ReplanCandidate
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &candidate); err != nil {
		return graph.L2ReplanRecord{}, fmt.Errorf("invalid L2 replan JSON: %w", err)
	}
	record := graph.L2ReplanRecord{
		PublicationHash: graph.HashJSONOrEmpty(publication), CriticHash: graph.HashJSONOrEmpty(critic), ArbitrationHash: graph.HashJSONOrEmpty(arbitration),
		Action: strings.TrimSpace(candidate.Action), Reason: strings.TrimSpace(candidate.Reason), Instructions: strings.TrimSpace(candidate.Instructions), EvidenceIDs: contract.NormalizeStrings(candidate.EvidenceIDs),
	}
	if err := graph.ValidateL2ReplanRecord(record, publication, critic, arbitration); err != nil {
		return graph.L2ReplanRecord{}, err
	}
	return record, nil
}

func (p *ReasonixL1Arbiter) Arbitrate(ctx context.Context, workspace string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord, contextView string) (graph.L1ArbitrationRecord, string, error) {
	prompt, err := l1ArbitrationPrompt(publication, critic, contextView)
	if err != nil {
		return graph.L1ArbitrationRecord{}, "", err
	}
	return runStructuredRole(ctx, structuredRoleCall[graph.L1ArbitrationRecord]{
		Options: p.Options, Workspace: workspace, Role: control.AIPRoleAligner,
		Label: "l1-arbiter", RepairLabel: "l1-arbiter-contract-repair", ContractName: "L1 arbitration", Prompt: prompt,
		Parse: func(raw string) (graph.L1ArbitrationRecord, error) {
			return parseL1ArbitrationRecord(raw, publication, critic)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return prompt + fmt.Sprintf(`

Your previous output was invalid: %s
Invalid output: %s
Repair the JSON contract once. On a harness-verified publication with l2_critic.recommendation=continue_checker, "stop" means stop the whole task and is contradictory. Use continue_checker when no blocker remains, or use meta_critic, research, or ask_user to identify and resolve a concrete blocker.`, parseErr, raw), nil
		},
	})
}

func parseL1ArbitrationRecord(raw string, publication graph.L3OutcomePublication, critic graph.L2CriticRecord) (graph.L1ArbitrationRecord, error) {
	var candidate l1ArbitrationCandidate
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &candidate); err != nil {
		return graph.L1ArbitrationRecord{}, fmt.Errorf("invalid L1 arbitration JSON: %w", err)
	}
	if !graph.ValidArbitrationDecision(candidate.Decision) || strings.TrimSpace(candidate.Reason) == "" {
		return graph.L1ArbitrationRecord{}, fmt.Errorf("invalid L1 arbitration decision")
	}
	if !subset(candidate.EvidenceIDs, publication.EvidenceIDs) {
		return graph.L1ArbitrationRecord{}, fmt.Errorf("L1 arbitration referenced unavailable evidence")
	}
	record := graph.L1ArbitrationRecord{PublicationHash: graph.HashJSONOrEmpty(publication), CriticHash: graph.HashJSONOrEmpty(critic), Decision: candidate.Decision, Reason: strings.TrimSpace(candidate.Reason), EvidenceIDs: contract.NormalizeStrings(candidate.EvidenceIDs), Context: strings.TrimSpace(candidate.Context)}
	if err := graph.ValidateArbitrationAgainstEvidence(record, publication, critic); err != nil {
		return graph.L1ArbitrationRecord{}, err
	}
	return record, nil
}

func l1ArbitrationPrompt(publication graph.L3OutcomePublication, critic graph.L2CriticRecord, contextView string) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Publication        graph.L3OutcomePublication `json:"publication"`
		Critic             graph.L2CriticRecord       `json:"l2_critic"`
		Context            string                     `json:"context_view"`
		AllowedEvidenceIDs []string                   `json:"allowed_evidence_ids"`
	}{publication, critic, contextView, contract.NormalizeStrings(publication.EvidenceIDs)})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are AIP L1. Decide the next bounded action using only published facts. Do not read private transcripts or hidden tests. You cannot change frozen task, scope, acceptance, permissions, budget floor, or ready state. The l2_critic section is advisory analysis, not an Evidence ID. For evidence_ids, cite only exact values in allowed_evidence_ids. When the Critic says public evidence is insufficient and no code change is required, choose inspect_runtime before authorizing any new Builder attempt. inspect_runtime performs only a Host-owned read-only inspection of the candidate checkpoint, lifecycle, runtime mount receipt, and already captured public stdout/stderr. The decision stop stops the entire task; it never means stop repairing and continue. When Harness is verified and the Critic recommends continue_checker, choose continue_checker if no concrete blocker remains, or choose meta_critic, research, or ask_user to resolve a concrete concern. Return JSON only:
{"decision":"retry_l3|replan_l2|research|ask_user|meta_critic|inspect_runtime|stop|continue_checker","reason":"short evidence-bound reason","evidence_ids":["exact allowed evidence id"],"l3_advisory_context":"short safe instructions without changing authority"}
%s`, string(payload)), nil
}

func (p *ReasonixL1DeliveryReporter) Report(ctx context.Context, workspace string, publication graph.L3OutcomePublication, contextView string) (graph.L1DeliveryReport, string, error) {
	prompt, err := l1DeliveryPrompt(publication, p.Context, contextView, "", "")
	if err != nil {
		return graph.L1DeliveryReport{}, "", err
	}
	return runStructuredRole(ctx, structuredRoleCall[graph.L1DeliveryReport]{
		Options: p.Options, Workspace: workspace, Role: control.AIPRoleAligner,
		Label: "l1-delivery", RepairLabel: "l1-delivery-contract-repair", ContractName: "L1 delivery", Prompt: prompt,
		Parse: func(raw string) (graph.L1DeliveryReport, error) {
			return parseL1DeliveryReport(raw, p.Context, publication)
		},
		RepairPrompt: func(raw string, parseErr error) (string, error) {
			return l1DeliveryPrompt(publication, p.Context, contextView, raw, parseErr.Error())
		},
	})
}

func l1DeliveryPrompt(publication graph.L3OutcomePublication, deliveryContext graph.L1DeliveryContext, contextView, invalidOutput, contractError string) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Publication        graph.L3OutcomePublication `json:"publication"`
		DeliveryContext    graph.L1DeliveryContext    `json:"delivery_context"`
		Context            string                     `json:"context_view"`
		AllowedEvidenceIDs []string                   `json:"allowed_evidence_ids"`
		InvalidOutput      string                     `json:"invalid_output,omitempty"`
		ContractError      string                     `json:"contract_error,omitempty"`
	}{publication, deliveryContext, contextView, contract.NormalizeStrings(publication.EvidenceIDs), invalidOutput, contractError})
	if err != nil {
		return "", err
	}
	mode := "Produce"
	if invalidOutput != "" || contractError != "" {
		mode = "Repair invalid_output using contract_error, preserving only facts supported by publication"
	}
	presentation := "Use standard engineering prose that remains easy for a non-specialist to inspect."
	switch deliveryContext.DeliveryStyle {
	case "compact":
		presentation = "Use compact prose and avoid repetition, while retaining every required evidence-backed field."
	case "detailed":
		presentation = "Explain each created file, module, or changed behavior separately so the user can inspect the result without reading a diff."
	}
	if deliveryContext.ExplanationStyle == "foundational" {
		presentation += " Define necessary technical terms in plain language."
	}
	return fmt.Sprintf(`You are AIP L1 delivery reporter. %s a user-facing engineering explanation from the supplied published facts and frozen delivery context. Do not ask the user to inspect or compare a diff.

For greenfield work, explain the code modules that were created, each module's function, and the purpose of every changed file. For existing-code modifications, name concrete symbols, functions, classes, sections, or other code locations and explain the code-level and user-visible behavior change. For mixed work, do both.

Explain every important design choice with its reason and evidence basis, benefits, drawbacks, alternatives, risks, mitigations, and reversibility. Every decision array field must contain at least one non-empty item. When no material alternative, drawback, or risk is supported by the published facts, state that limitation explicitly instead of omitting the field or inventing one. Use only paths in publication.changed_paths. Never invent code, evidence, test results, or locations. Hidden test source, execution transcript, and private reasoning are unavailable. Never claim unknown results are verified. A verified claim must cite harness plus the configured checker gate; publication.checker_verdict tells whether that gate was a fresh review or a host-recorded mechanical skip.

Only values in allowed_evidence_ids may appear in any evidence_ids field. The context_view can contain trace labels such as scope-approval, frozen-task, acceptance-plan, or source-snapshot; those labels are context references, not delivery evidence, and must never be cited. Omit optional evidence_ids rather than using any label outside allowed_evidence_ids.

delivery_context.pre_run_forecast is a host-recorded prediction made before execution. Copy it exactly. It is not historical success, does not override Harness, and cannot be revised after seeing the result.

Only describe implementation work in modules and file_changes. Describe Verifier-owned frozen test or acceptance files only in verification_assets; never present them as implementation work.

%s

Return one JSON object only with this exact shape:
{"work_kind":"greenfield|modification|mixed","summary":"plain-language result","modules":[{"name":"module","purpose":"what it does","files":["implementation changed path only"],"functions":["behavior or responsibility"],"evidence_ids":["optional exact evidence id"]}],"file_changes":[{"path":"implementation changed path only","change_kind":"created|modified","purpose":"why this implementation file exists or changed","locations":["symbol or section; required for modified files"],"details":["concrete code behavior"],"user_impact":["observable effect"],"evidence_ids":["optional exact evidence id"]}],"verification_assets":[{"path":"Verifier acceptance path only","change_kind":"created|modified","purpose":"what this frozen verification asset checks","locations":["test symbol or section; required for modified files"],"details":["verification behavior"],"user_impact":["how it proves or limits the result"],"evidence_ids":["optional exact evidence id"]}],"decisions":[{"choice":"decision","why":"reason","basis":["fact or requirement"],"benefits":["benefit"],"drawbacks":["drawback"],"alternatives":["alternative"],"risks":["risk"],"mitigations":["mitigation"],"reversibility":"how to undo","evidence_ids":["optional exact evidence id"]}],"pre_run_forecast":{"capability_key":"","model":"","low":0,"high":0,"basis":[],"assumptions":[],"failure_factors":[],"recorded_before_run":false,"historical_samples":0},"claims":[{"statement":"fact","status":"verified|partial|unknown|failed","evidence_ids":["harness","checker"]}],"risks":["remaining risk"],"rollback":"rollback method","evidence_ids":["harness","checker"]}
%s`, mode, presentation, string(payload)), nil
}

func parseL1DeliveryReport(raw string, deliveryContext graph.L1DeliveryContext, publication graph.L3OutcomePublication) (graph.L1DeliveryReport, error) {
	var report graph.L1DeliveryReport
	if err := json.Unmarshal([]byte(normalizeJSONObject(raw)), &report); err != nil {
		return graph.L1DeliveryReport{}, fmt.Errorf("invalid L1 delivery JSON: %w", err)
	}
	// Work classification and the pre-run forecast are host-owned. The model
	// explains them but cannot reclassify the task or rewrite a prediction after
	// observing the implementation result.
	report.WorkKind = deliveryContext.WorkKind
	report.Forecast = deliveryContext.Forecast
	if err := graph.ValidateDeliveryExplanation(report, deliveryContext, publication); err != nil {
		return graph.L1DeliveryReport{}, err
	}
	for _, claim := range report.Claims {
		if claim.Status == graph.ClaimVerified && len(claim.EvidenceIDs) == 0 {
			return graph.L1DeliveryReport{}, fmt.Errorf("verified L1 claim has no evidence")
		}
	}
	return report, nil
}

// roleReadResult is the complete, auditable result of one isolated read-only
// role session. Keep the transcript at this boundary rather than teaching
// individual role implementations how controllers and sinks are constructed.
type roleReadResult struct {
	Output     string
	SessionID  string
	Transcript string
}

func (p ReasonixOptions) readOnlyResult(ctx context.Context, workspace string, role control.AIPRole, label, prompt string, readPaths ...string) (roleReadResult, error) {
	return p.readOnlyResultWithResearch(ctx, workspace, role, label, prompt, false, readPaths...)
}

func (p ReasonixOptions) readOnlyResultWithResearch(ctx context.Context, workspace string, role control.AIPRole, label, prompt string, allowResearch bool, readPaths ...string) (roleReadResult, error) {
	return p.readOnlyResultWithResearchTimeout(ctx, workspace, role, label, prompt, allowResearch, 0, readPaths...)
}

func (p ReasonixOptions) readOnlyResultWithResearchTimeout(ctx context.Context, workspace string, role control.AIPRole, label, prompt string, allowResearch bool, timeout time.Duration, readPaths ...string) (roleReadResult, error) {
	if p.Runtime != nil && role == control.AIPRoleAligner {
		return p.parentL1Result(ctx, workspace, label, prompt, readPaths...)
	}
	sink := &captureSink{}
	policy := structuredReadOnlyPolicy(readPaths)
	policy.AllowResearch = allowResearch
	if allowResearch {
		policy.NoTools = false
	}
	ctrl, err := buildController(ctx, workspace, p, role, policy, sink)
	if err != nil {
		return roleReadResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	if p.Budget != nil {
		if err := p.Budget.BeginRoleCall(label, ctrl.SessionPath()); err != nil {
			return roleReadResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
		}
		defer func() { p.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	}
	if err := p.runAIPReadOnlyTurnWithTimeout(ctx, ctrl, prompt, timeout); err != nil {
		if p.Budget != nil {
			_ = p.Budget.AddMoney(sink.Money())
		}
		return roleReadResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if p.Budget != nil {
		if err := p.Budget.AddMoney(sink.Money()); err != nil {
			return roleReadResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
		}
	}
	return roleReadResult{Output: sink.LastMessage(), SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, nil
}

// parentL1Result preserves the user-facing AIP session for L1
// understanding, arbitration, and delivery while retaining the same typed
// output and isolated read-only tool boundary used by child-role calls.
func (p ReasonixOptions) parentL1Result(ctx context.Context, workspace, label, prompt string, readPaths ...string) (roleReadResult, error) {
	factory, ok := p.Factory.(ParentExecutionRegistryFactory)
	if !ok {
		return roleReadResult{}, fmt.Errorf("AIP parent L1 requires a native isolated registry factory")
	}
	policy := structuredReadOnlyPolicy(readPaths)
	registry, err := factory.NewAIPParentRegistry(ctx, workspace, control.AIPRoleAligner, policy)
	if err != nil {
		return roleReadResult{}, err
	}
	runtimePort := p.Runtime
	sessionID := runtimePort.SessionID()
	if p.Budget != nil {
		if err := p.Budget.BeginRoleCall(label, sessionID); err != nil {
			return roleReadResult{SessionID: sessionID}, err
		}
	}
	var result control.TaskSpanResult
	run := func(callCtx context.Context) error {
		request := control.TaskSpanRequest{Prompt: prompt, WorkspaceRoot: workspace, Registry: registry, Policy: policy}
		var runErr error
		if strings.Contains(label, "delivery") {
			result, runErr = runtimePort.RunTaskSpan(callCtx, control.TaskSpanDeliver, request)
		} else {
			result, runErr = runtimePort.RunTaskSpan(callCtx, control.TaskSpanUnderstand, request)
		}
		return runErr
	}
	runErr := p.runModelCall(ctx, defaultAIPReadOnlyCallTimeout, run)
	if p.Budget != nil {
		p.Budget.CompleteCall(sessionID, result.Transcript)
		if err := p.Budget.AddMoney(result.Cost); err != nil && runErr == nil {
			runErr = err
		}
	}
	if result.SessionID == "" {
		result.SessionID = sessionID
	}
	return roleReadResult{Output: result.Response, SessionID: result.SessionID, Transcript: result.Transcript}, runErr
}

func (p ReasonixOptions) readOnly(ctx context.Context, workspace string, role control.AIPRole, label, prompt string, readPaths ...string) (string, string, error) {
	result, err := p.readOnlyResult(ctx, workspace, role, label, prompt, readPaths...)
	return result.Output, result.SessionID, err
}

func structuredReadOnlyPolicy(readPaths []string) control.AIPPolicySpec {
	paths := contract.NormalizeStrings(readPaths)
	return control.AIPPolicySpec{ReadPaths: paths, ReadOnly: true, NoTools: len(paths) == 0}
}

func subset(values, allowed []string) bool {
	set := map[string]bool{}
	for _, value := range allowed {
		set[value] = true
	}
	for _, value := range values {
		if !set[value] {
			return false
		}
	}
	return true
}
