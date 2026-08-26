package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
	"reasonix/internal/control"
)

type ReasonixReflector struct{ Options ReasonixOptions }

type ReflectionResult struct {
	Report     reflection.Report
	SessionID  string
	Transcript string
}

type reflectionCandidate struct {
	Feasibility        []reflection.FeasibilityPart     `json:"feasibility"`
	Decisions          []reflection.DecisionExplanation `json:"decisions"`
	Research           []reflection.ResearchRecord      `json:"research"`
	ResearchSkipReason string                           `json:"research_skip_reason"`
	Forecast           reflection.ModelForecast         `json:"forecast"`
	Implemented        []string                         `json:"implemented"`
	NotImplemented     []string                         `json:"not_implemented"`
	ResidualRisks      []string                         `json:"residual_risks"`
	ManualChecks       []string                         `json:"manual_checks"`
	EvidenceRefs       []string                         `json:"evidence_refs"`
}

// reflectionWireCandidate accepts a single object for list-shaped report
// fields. Some providers serialize a single feasibility/decision/research item
// that way; normalizing that unambiguous shape avoids a billable repair call
// without adding or changing any model-authored claim.
type reflectionWireCandidate struct {
	Feasibility        json.RawMessage          `json:"feasibility"`
	Decisions          json.RawMessage          `json:"decisions"`
	Research           json.RawMessage          `json:"research"`
	ResearchSkipReason string                   `json:"research_skip_reason"`
	Forecast           reflection.ModelForecast `json:"forecast"`
	Implemented        []string                 `json:"implemented"`
	NotImplemented     []string                 `json:"not_implemented"`
	ResidualRisks      []string                 `json:"residual_risks"`
	ManualChecks       []string                 `json:"manual_checks"`
	EvidenceRefs       []string                 `json:"evidence_refs"`
}

func (r *ReasonixReflector) PreReflect(ctx context.Context, rawRequest, workspaceRoot string, evidencePaths []string, trigger reflection.ResearchTrigger) (ReflectionResult, error) {
	if r.Options.Budget != nil {
		if err := r.Options.Budget.StartError(); err != nil {
			return ReflectionResult{}, fmt.Errorf("AIP cannot start pre-reflection: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadPaths: contract.NormalizeStrings(evidencePaths), ReadOnly: true, AllowResearch: trigger.Required}
	ctrl, err := buildController(ctx, workspaceRoot, r.Options, control.AIPRoleReflector, policy, sink)
	if err != nil {
		return ReflectionResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	inputHash, err := contract.SHA256(struct {
		Request  string                     `json:"request"`
		Evidence []string                   `json:"evidence"`
		Trigger  reflection.ResearchTrigger `json:"research_trigger"`
	}{rawRequest, contract.NormalizeStrings(evidencePaths), trigger})
	if err != nil {
		return ReflectionResult{}, err
	}
	if err := r.Options.Budget.BeginRoleCall("pre-reflector", ctrl.SessionPath()); err != nil {
		return ReflectionResult{}, err
	}
	defer func() { r.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := r.Options.runAIPReadOnlyTurn(ctx, ctrl, preReflectionPrompt(rawRequest, evidencePaths, trigger, r.Options.Model)); err != nil {
		_ = r.Options.Budget.AddMoney(sink.Money())
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if err := r.Options.Budget.AddMoney(sink.Money()); err != nil {
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	report, err := parseReflectionReport(sink.LastMessage(), reflection.PhasePre, inputHash, "", r.Options.Model)
	if err == nil {
		report = normalizeAttributableResearch(report)
		err = reflection.ValidateReport(report, trigger)
	}
	if err != nil {
		repaired, repairSession, repairTranscript, repairErr := r.repairReport(ctx, workspaceRoot, reflection.PhasePre, inputHash, "", sink.LastMessage(), err)
		transcript := strings.TrimSpace(sink.JSONL() + "\n" + repairTranscript)
		if repairErr != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("pre-reflection format repair remained invalid after %v: %w", err, repairErr)
		}
		report = normalizeAttributableResearch(repaired)
		if err := reflection.ValidateReport(report, trigger); err != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("pre-reflection format repair remained invalid: %w", err)
		}
		report, err = bindResearchEvidence(report, trigger, sink.JSONL())
		if err != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, err
		}
		return ReflectionResult{Report: report, SessionID: repairSession, Transcript: transcript}, nil
	}
	report, err = bindResearchEvidence(report, trigger, sink.JSONL())
	if err != nil {
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	return ReflectionResult{Report: report, SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, nil
}

func (r *ReasonixReflector) PostReflect(ctx context.Context, workspaceRoot string, program semantic.BehaviorProgram, receipt aipruntime.VerificationReceipt, forecastRef string) (ReflectionResult, error) {
	if r.Options.Budget != nil {
		if err := r.Options.Budget.StartError(); err != nil {
			return ReflectionResult{}, fmt.Errorf("AIP cannot start post-reflection: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadOnly: true}
	ctrl, err := buildController(ctx, workspaceRoot, r.Options, control.AIPRoleReflector, policy, sink)
	if err != nil {
		return ReflectionResult{}, err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	programHash, err := contract.SHA256(semantic.Normalize(program))
	if err != nil {
		return ReflectionResult{}, err
	}
	if err := r.Options.Budget.BeginRoleCall("post-reflector", ctrl.SessionPath()); err != nil {
		return ReflectionResult{}, err
	}
	defer func() { r.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	prompt, err := postReflectionPrompt(program, receipt)
	if err != nil {
		return ReflectionResult{}, err
	}
	if err := r.Options.runAIPReadOnlyTurn(ctx, ctrl, prompt); err != nil {
		_ = r.Options.Budget.AddMoney(sink.Money())
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if err := r.Options.Budget.AddMoney(sink.Money()); err != nil {
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	report, err := parseReflectionReport(sink.LastMessage(), reflection.PhasePost, programHash, forecastRef, r.Options.Model)
	if err != nil {
		repaired, repairSession, repairTranscript, repairErr := r.repairReport(ctx, workspaceRoot, reflection.PhasePost, programHash, forecastRef, sink.LastMessage(), err)
		transcript := strings.TrimSpace(sink.JSONL() + "\n" + repairTranscript)
		if repairErr != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("post-reflection format repair remained invalid after %v: %w", err, repairErr)
		}
		report = normalizeAttributableResearch(repaired)
		if err := reflection.ValidateReport(report, reflection.ResearchTrigger{}); err != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, fmt.Errorf("post-reflection format repair remained invalid: %w", err)
		}
		if err := validatePostReflectionEvidence(report, receipt); err != nil {
			return ReflectionResult{SessionID: repairSession, Transcript: transcript}, err
		}
		return ReflectionResult{Report: report, SessionID: repairSession, Transcript: transcript}, nil
	}
	if err := reflection.ValidateReport(report, reflection.ResearchTrigger{}); err != nil {
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	if err := validatePostReflectionEvidence(report, receipt); err != nil {
		return ReflectionResult{SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, err
	}
	return ReflectionResult{Report: report, SessionID: ctrl.SessionPath(), Transcript: sink.JSONL()}, nil
}

func (r *ReasonixReflector) repairReport(ctx context.Context, workspaceRoot string, phase reflection.Phase, programHash, forecastRef, invalidOutput string, parseErr error) (reflection.Report, string, string, error) {
	if r.Options.Budget != nil {
		if err := r.Options.Budget.StartError(); err != nil {
			return reflection.Report{}, "", "", fmt.Errorf("AIP cannot start reflection format repair: %w", err)
		}
	}
	sink := &captureSink{}
	policy := control.AIPPolicySpec{ReadOnly: true, AllowResearch: false}
	ctrl, err := buildController(ctx, workspaceRoot, r.Options, control.AIPRoleReflector, policy, sink)
	if err != nil {
		return reflection.Report{}, "", "", err
	}
	defer ctrl.Close()
	ctrl.SetAIPPolicy(policy)
	role := string(phase) + "-reflector-format-repair"
	if err := r.Options.Budget.BeginRoleCall(role, ctrl.SessionPath()); err != nil {
		return reflection.Report{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	defer func() { r.Options.Budget.CompleteCall(ctrl.SessionPath(), sink.JSONL()) }()
	if err := r.Options.runAIPReadOnlyTurn(ctx, ctrl, reflectionRepairPrompt(phase, invalidOutput, parseErr.Error())); err != nil {
		_ = r.Options.Budget.AddMoney(sink.Money())
		return reflection.Report{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	if err := r.Options.Budget.AddMoney(sink.Money()); err != nil {
		return reflection.Report{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	report, err := parseReflectionReport(sink.LastMessage(), phase, programHash, forecastRef, r.Options.Model)
	if err != nil {
		return reflection.Report{}, ctrl.SessionPath(), sink.JSONL(), err
	}
	return report, ctrl.SessionPath(), sink.JSONL(), nil
}

func validatePostReflectionEvidence(report reflection.Report, receipt aipruntime.VerificationReceipt) error {
	for _, ref := range report.EvidenceRefs {
		if isVerificationReceiptReference(ref, receipt) {
			return nil
		}
	}
	return errors.New("post-reflection does not reference the harness verification receipt")
}

func isVerificationReceiptReference(ref string, receipt aipruntime.VerificationReceipt) bool {
	ref = strings.TrimSpace(ref)
	if ref == "verification-receipt.json" || ref != "" && (ref == receipt.ReceiptSHA256 || ref == receipt.DiffSHA256) {
		return true
	}
	lowerRef := strings.ToLower(ref)
	token := strings.TrimSpace(strings.Fields(lowerRef)[0])
	for _, prefix := range []string{
		"verification_receipt.command_results",
		"verification_receipt.checker_verdicts",
		"verification_receipt.harness_verified",
		"verification_receipt.state",
		"verification_receipt.stop_reason",
		"verification_receipt.receipt_sha256",
		"verification_receipt.diff_sha256",
	} {
		if strings.HasPrefix(token, prefix) {
			return true
		}
	}
	if strings.HasPrefix(lowerRef, "verification_receipt:") {
		actualFields := []string{
			fmt.Sprintf("harness_verified=%t", receipt.HarnessVerified),
			"state=" + strings.ToLower(string(receipt.State)),
			"stop_reason=" + strings.ToLower(strings.TrimSpace(receipt.StopReason)),
		}
		if receipt.ReceiptSHA256 != "" {
			actualFields = append(actualFields, "receipt_sha256="+strings.ToLower(receipt.ReceiptSHA256))
		}
		if receipt.DiffSHA256 != "" {
			actualFields = append(actualFields, "diff_sha256="+strings.ToLower(receipt.DiffSHA256))
		}
		for _, field := range actualFields {
			if !strings.HasSuffix(field, "=") && strings.Contains(lowerRef, field) {
				return true
			}
		}
	}
	return false
}

func parseReflectionReport(text string, phase reflection.Phase, programHash, forecastRef, model string) (reflection.Report, error) {
	candidate, err := decodeReflectionCandidate(text)
	if err != nil {
		return reflection.Report{}, fmt.Errorf("invalid reflection output: %w", err)
	}
	for index := range candidate.Research {
		candidate.Research[index].RetrievedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	report := reflection.Report{
		Version: reflection.Version, Phase: phase, ProgramSHA256: programHash,
		Feasibility: candidate.Feasibility, Decisions: candidate.Decisions,
		Research: candidate.Research, ResearchSkipReason: strings.TrimSpace(candidate.ResearchSkipReason),
		Implemented: candidate.Implemented, NotImplemented: candidate.NotImplemented,
		ResidualRisks: candidate.ResidualRisks, ManualChecks: candidate.ManualChecks,
		EvidenceRefs: candidate.EvidenceRefs, ForecastRef: strings.TrimSpace(forecastRef),
	}
	if phase == reflection.PhasePre {
		candidate.Forecast.Model = strings.TrimSpace(model)
		candidate.Forecast.RecordedBeforeRun = true
		report.Forecast = candidate.Forecast
	}
	return report, nil
}

func decodeReflectionCandidate(text string) (reflectionCandidate, error) {
	var wire reflectionWireCandidate
	if err := decodeModelJSON(text, &wire); err != nil {
		return reflectionCandidate{}, err
	}
	feasibility, err := decodeObjectOrArray[reflection.FeasibilityPart](wire.Feasibility)
	if err != nil {
		return reflectionCandidate{}, fmt.Errorf("feasibility: %w", err)
	}
	decisions, err := decodeObjectOrArray[reflection.DecisionExplanation](wire.Decisions)
	if err != nil {
		return reflectionCandidate{}, fmt.Errorf("decisions: %w", err)
	}
	research, err := decodeObjectOrArray[reflection.ResearchRecord](wire.Research)
	if err != nil {
		return reflectionCandidate{}, fmt.Errorf("research: %w", err)
	}
	return reflectionCandidate{
		Feasibility: feasibility, Decisions: decisions, Research: research,
		ResearchSkipReason: wire.ResearchSkipReason, Forecast: wire.Forecast,
		Implemented: wire.Implemented, NotImplemented: wire.NotImplemented,
		ResidualRisks: wire.ResidualRisks, ManualChecks: wire.ManualChecks,
		EvidenceRefs: wire.EvidenceRefs,
	}, nil
}

func decodeObjectOrArray[T any](raw json.RawMessage) ([]T, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var many []T
	if err := json.Unmarshal(raw, &many); err == nil {
		return many, nil
	}
	var one T
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, err
	}
	return []T{one}, nil
}

// normalizeAttributableResearch removes only research records that cannot be
// treated as research evidence at all. Original model output remains in the
// transcript; the persisted report records the host rejection beside a valid
// source-backed record. If none are attributable, strict validation still
// fails and the normal one-shot repair path remains in control.
func normalizeAttributableResearch(report reflection.Report) reflection.Report {
	if len(report.Research) == 0 {
		return report
	}
	kept := make([]reflection.ResearchRecord, 0, len(report.Research))
	dropped := make([]string, 0)
	changed := false
	for _, record := range report.Research {
		validSources := make([]reflection.ResearchSource, 0, len(record.Sources))
		rejected := append([]string(nil), record.Rejected...)
		for _, source := range record.Sources {
			if attributableResearchSource(source) {
				validSources = append(validSources, source)
				continue
			}
			changed = true
			rejected = append(rejected, "host-rejected unattributed research source: "+strings.TrimSpace(source.URL))
		}
		if strings.TrimSpace(record.Query) == "" || len(record.Findings) == 0 || strings.TrimSpace(record.Relevance) == "" || len(validSources) == 0 {
			label := strings.TrimSpace(record.Query)
			if label == "" {
				label = "unnamed record"
			}
			dropped = append(dropped, "host-dropped research record without an attributed HTTPS source: "+label)
			changed = true
			continue
		}
		record.Sources = validSources
		record.Rejected = contract.NormalizeStrings(rejected)
		kept = append(kept, record)
	}
	if len(kept) == 0 || !changed {
		return report
	}
	if len(dropped) > 0 {
		kept[0].Rejected = contract.NormalizeStrings(append(kept[0].Rejected, dropped...))
	}
	report.Research = kept
	return report
}

func attributableResearchSource(source reflection.ResearchSource) bool {
	parsed, err := url.Parse(strings.TrimSpace(source.URL))
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" &&
		strings.TrimSpace(source.Title) != "" && strings.TrimSpace(source.Kind) != "" && strings.TrimSpace(source.License) != ""
}

func bindResearchEvidence(report reflection.Report, trigger reflection.ResearchTrigger, transcript string) (reflection.Report, error) {
	if !trigger.Required {
		return report, nil
	}
	if !strings.Contains(transcript, `"Name":"web_fetch"`) && !strings.Contains(transcript, `"name":"web_fetch"`) &&
		!strings.Contains(transcript, `"Name":"web_search"`) && !strings.Contains(transcript, `"name":"web_search"`) {
		return reflection.Report{}, errors.New("risk-triggered reflection returned research without a recorded network tool call")
	}
	bound := report
	bound.Research = nil
	rejected := []string{}
	for _, record := range report.Research {
		verified := record
		verified.Sources = nil
		for _, source := range record.Sources {
			encoded, _ := json.Marshal(source.URL)
			if !strings.Contains(transcript, source.URL) && !strings.Contains(transcript, strings.Trim(string(encoded), `"`)) {
				rejected = append(rejected, "unverified source rejected: "+source.URL)
				continue
			}
			verified.Sources = append(verified.Sources, source)
		}
		if len(verified.Sources) > 0 {
			bound.Research = append(bound.Research, verified)
		}
	}
	if len(bound.Research) == 0 {
		return reflection.Report{}, errors.New("risk-triggered reflection has no research source backed by recorded network tool evidence")
	}
	bound.Research[0].Rejected = contract.NormalizeStrings(append(bound.Research[0].Rejected, rejected...))
	return bound, nil
}

func preReflectionPrompt(rawRequest string, evidencePaths []string, trigger reflection.ResearchTrigger, model string) string {
	payload, _ := contract.CanonicalJSON(struct {
		Request  string                     `json:"request"`
		Evidence []string                   `json:"evidence_paths"`
		Research reflection.ResearchTrigger `json:"research_trigger"`
		Model    string                     `json:"model"`
	}{rawRequest, contract.NormalizeStrings(evidencePaths), trigger, model})
	return fmt.Sprintf(`You are the independent AIP pre-work Reflector and user advocate.
Stand in the non-technical client's position. Determine what is directly achievable, approximately achievable, blocked, unknown, or needs a value decision. Do not implement, edit, install, freeze requirements, choose permissions, or declare success.
For every high-impact choice explain why, basis, benefits, drawbacks, risks, mitigations, reversibility, what can be done, what cannot be done, and unknowns.
If research_trigger.required is true, you must use an exposed read-only network tool before answering. Prefer official documentation, primary papers, and official GitHub repositories. GitHub's public search API may be fetched at https://api.github.com/search/repositories?q=<encoded-query>. Do not invent sources. Every source must record its license, or the literal value "not-stated" when the source does not state one.
Give a pre-run probability interval as a model forecast, with assumptions and failure factors. It is not evidence and cannot control execution.
Return one JSON object only, with no markdown fence or prose. Use this exact JSON contract:
%s
For pre phase, feasibility, decisions, and forecast must be populated. Use empty arrays for post-work-only fields.

Input:
%s`, reflectionOutputSchema, string(payload))
}

func postReflectionPrompt(program semantic.BehaviorProgram, receipt aipruntime.VerificationReceipt) (string, error) {
	payload, err := contract.CanonicalJSON(struct {
		Program semantic.BehaviorProgram       `json:"behavior_program"`
		Receipt aipruntime.VerificationReceipt `json:"verification_receipt"`
	}{semantic.Normalize(program), receipt})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`You are the independent AIP post-work Reflector and user advocate.
Read only the frozen behavior program and harness receipt. State what the evidence proves was implemented, what was not implemented, residual risks, and suggested manual checks. Do not infer success from model text, rewrite the program, alter acceptance, request permissions, or change runtime status. Unsupported claims must be listed as unknown or residual risk.
Return one JSON object only, with no markdown fence or prose. Use this exact JSON contract:
%s
Use empty arrays for pre-work-only fields. Every outcome claim must cite a receipt evidence reference.

Evidence:
%s`, reflectionOutputSchema, string(payload)), nil
}

func reflectionRepairPrompt(phase reflection.Phase, invalidOutput, parseError string) string {
	payload, _ := contract.CanonicalJSON(struct {
		Phase         reflection.Phase `json:"phase"`
		ParseError    string           `json:"parse_error"`
		InvalidOutput string           `json:"invalid_output"`
	}{phase, parseError, invalidOutput})
	return fmt.Sprintf(`You are performing one constrained AIP Reflector format repair.
Convert the supplied invalid output into the exact JSON contract below while preserving its existing semantic claims, decisions, source URLs, probability numbers, and evidence references.
Do not call tools. Do not research. Do not read files. Do not add facts, sources, requirements, recommendations, permissions, success claims, or verification claims. If a required value was omitted, represent that omission honestly as an unknown, residual risk, manual check, or not-implemented item rather than inventing evidence.
Return one JSON object only, with no markdown fence and no prose.

Exact contract:
%s
Use empty arrays for fields that do not apply to the phase. For pre phase, feasibility, decisions, and forecast must be populated; if no research was performed, research must be [] and research_skip_reason must explain why. For post phase, outcome fields and evidence_refs must be populated from the supplied output.

Repair input:
%s`, reflectionOutputSchema, string(payload))
}

const reflectionOutputSchema = `{
  "feasibility": [{"category":"direct|approximate|blocked|unknown|needs_decision","claim":"string","basis":"string"}],
  "decisions": [{"id":"string","choice":"string","why":"string","basis":["string"],"benefits":["string"],"drawbacks":["string"],"risks":["string"],"mitigations":["string"],"reversibility":"string","can_do":["string"],"cannot_do":["string"],"unknowns":["string"]}],
  "research": [{"query":"string","sources":[{"url":"https URL","title":"string","kind":"string","license":"string or not-stated"}],"findings":["string"],"relevance":"string","rejected":["string"]}],
  "research_skip_reason": "string",
  "forecast": {"capability_key":"string","low":0.0,"high":1.0,"basis":["string"],"assumptions":["string"],"failure_factors":["string"]},
  "implemented": ["string"],
  "not_implemented": ["string"],
  "residual_risks": ["string"],
  "manual_checks": ["string"],
  "evidence_refs": ["string"]
}`
