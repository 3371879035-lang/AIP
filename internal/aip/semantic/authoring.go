package semantic

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

const (
	MeaningFrameVersion   = "aip.meaning-frame/v1"
	DecisionAgendaVersion = "aip.decision-agenda/v1"
	SpecCheckVersion      = "aip.spec-check/v1"
)

type MeaningRequirement struct {
	ID          string                        `json:"id"`
	Description string                        `json:"description,omitempty"`
	Semantics   contract.RequirementSemantics `json:"semantics"`
	SourceRefs  []string                      `json:"source_refs"`
	DecisionIDs []string                      `json:"decision_ids,omitempty"`
}

type MeaningFrame struct {
	Version            string                      `json:"version"`
	ID                 string                      `json:"id"`
	RawRequest         string                      `json:"raw_request"`
	Goal               string                      `json:"goal"`
	ObservableOutcomes []string                    `json:"observable_outcomes"`
	Actors             []string                    `json:"actors,omitempty"`
	Triggers           []string                    `json:"triggers,omitempty"`
	Inputs             []string                    `json:"inputs,omitempty"`
	Outputs            []string                    `json:"outputs,omitempty"`
	Rules              []string                    `json:"rules,omitempty"`
	Invariants         []string                    `json:"invariants,omitempty"`
	NonGoals           []string                    `json:"non_goals,omitempty"`
	PrivacyBoundaries  []string                    `json:"privacy_boundaries,omitempty"`
	Reversibility      string                      `json:"reversibility,omitempty"`
	AcceptanceMode     string                      `json:"acceptance_mode,omitempty"`
	Requirements       []MeaningRequirement        `json:"requirements"`
	Unknowns           []contract.IntentUnknown    `json:"unknowns,omitempty"`
	Decisions          []contract.GuidanceDecision `json:"decisions,omitempty"`
	EvidenceRefs       []string                    `json:"evidence_refs,omitempty"`
	ExplanationLevel   contract.ExplanationLevel   `json:"explanation_level"`
}

type DecisionAgenda struct {
	Version      string                      `json:"version"`
	MeaningID    string                      `json:"meaning_id"`
	MaxQuestions int                         `json:"max_questions"`
	Questions    []contract.IntentUnknown    `json:"questions"`
	Decisions    []contract.GuidanceDecision `json:"decisions,omitempty"`
}

type SpecCheckVerdict string

const (
	SpecCheckPass       SpecCheckVerdict = "pass"
	SpecCheckNeedsInput SpecCheckVerdict = "needs_input"
	SpecCheckBlocked    SpecCheckVerdict = "blocked"
)

type SpecFinding struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Summary   string `json:"summary"`
	ClaimRef  string `json:"claim_ref"`
	SourceRef string `json:"source_ref"`
}

type SpecCheckResult struct {
	Version            string           `json:"version"`
	MeaningFrameSHA256 string           `json:"meaning_frame_sha256"`
	Verdict            SpecCheckVerdict `json:"verdict"`
	Findings           []SpecFinding    `json:"findings,omitempty"`
	EvidenceRefs       []string         `json:"evidence_refs,omitempty"`
	SessionID          string           `json:"session_id,omitempty"`
	CallID             string           `json:"call_id,omitempty"`
}

func NormalizeMeaningFrame(in MeaningFrame) MeaningFrame {
	in.Version = MeaningFrameVersion
	in.ID = strings.TrimSpace(in.ID)
	in.RawRequest = strings.TrimSpace(in.RawRequest)
	in.Goal = strings.TrimSpace(in.Goal)
	in.ObservableOutcomes = normalizeStrings(in.ObservableOutcomes)
	in.Actors = normalizeStrings(in.Actors)
	in.Triggers = normalizeStrings(in.Triggers)
	in.Inputs = normalizeStrings(in.Inputs)
	in.Outputs = normalizeStrings(in.Outputs)
	in.Rules = normalizeStrings(in.Rules)
	in.Invariants = normalizeStrings(in.Invariants)
	in.NonGoals = normalizeStrings(in.NonGoals)
	in.PrivacyBoundaries = normalizeStrings(in.PrivacyBoundaries)
	in.Reversibility = strings.TrimSpace(in.Reversibility)
	in.AcceptanceMode = strings.TrimSpace(in.AcceptanceMode)
	in.EvidenceRefs = normalizeStrings(in.EvidenceRefs)
	for index := range in.Requirements {
		requirement := &in.Requirements[index]
		requirement.ID = strings.TrimSpace(requirement.ID)
		requirement.Description = strings.TrimSpace(requirement.Description)
		requirement.Semantics = contract.NormalizeRequirementSemantics(requirement.Semantics)
		requirement.SourceRefs = normalizeStrings(requirement.SourceRefs)
		requirement.DecisionIDs = normalizeStrings(requirement.DecisionIDs)
	}
	sort.Slice(in.Requirements, func(i, j int) bool { return in.Requirements[i].ID < in.Requirements[j].ID })
	for index := range in.Unknowns {
		in.Unknowns[index].ID = strings.TrimSpace(in.Unknowns[index].ID)
		in.Unknowns[index].Question = strings.TrimSpace(in.Unknowns[index].Question)
		in.Unknowns[index].Reason = strings.TrimSpace(in.Unknowns[index].Reason)
	}
	sort.SliceStable(in.Unknowns, func(i, j int) bool {
		left, right := decisionQuestionPriority(in.Unknowns[i].ID), decisionQuestionPriority(in.Unknowns[j].ID)
		if left != right {
			return left < right
		}
		return in.Unknowns[i].ID < in.Unknowns[j].ID
	})
	sort.Slice(in.Decisions, func(i, j int) bool { return in.Decisions[i].QuestionID < in.Decisions[j].QuestionID })
	return in
}

func ValidateMeaningFrame(in MeaningFrame) error {
	in = NormalizeMeaningFrame(in)
	if in.ID == "" || in.RawRequest == "" || in.Goal == "" {
		return errors.New("meaning frame requires id, raw request, and goal")
	}
	knownEvidence := map[string]bool{"source:user-request": true}
	for _, ref := range in.EvidenceRefs {
		knownEvidence[ref] = true
	}
	knownDecisions := map[string]bool{}
	for _, decision := range in.Decisions {
		knownDecisions[decision.QuestionID] = true
	}
	seen := map[string]bool{}
	for _, requirement := range in.Requirements {
		if requirement.ID == "" || seen[requirement.ID] || requirement.Semantics.ObservableResult == "" {
			return fmt.Errorf("invalid or duplicate meaning requirement %q", requirement.ID)
		}
		seen[requirement.ID] = true
		if len(requirement.SourceRefs) == 0 && len(requirement.DecisionIDs) == 0 {
			return fmt.Errorf("meaning requirement %q has no provenance", requirement.ID)
		}
		for _, ref := range requirement.SourceRefs {
			if !knownEvidence[ref] {
				return fmt.Errorf("meaning requirement %q references unknown evidence %q", requirement.ID, ref)
			}
		}
		for _, id := range requirement.DecisionIDs {
			if !knownDecisions[id] {
				return fmt.Errorf("meaning requirement %q references unknown decision %q", requirement.ID, id)
			}
		}
	}
	if len(in.Requirements) == 0 && !hasHighImpactUnknown(in.Unknowns) {
		return errors.New("meaning frame has no structured requirements")
	}
	return nil
}

func BuildDecisionAgenda(frame MeaningFrame, maxQuestions int) (DecisionAgenda, error) {
	frame = NormalizeMeaningFrame(frame)
	if maxQuestions <= 0 {
		maxQuestions = 5
	}
	if maxQuestions > 5 {
		maxQuestions = 5
	}
	questions := make([]contract.IntentUnknown, 0, len(frame.Unknowns))
	for _, unknown := range frame.Unknowns {
		if unknown.Impact == contract.ImpactHigh {
			questions = append(questions, unknown)
		}
	}
	if len(questions) > maxQuestions {
		questions = questions[:maxQuestions]
	}
	return DecisionAgenda{
		Version: DecisionAgendaVersion, MeaningID: frame.ID, MaxQuestions: maxQuestions,
		Questions: questions, Decisions: append([]contract.GuidanceDecision(nil), frame.Decisions...),
	}, nil
}

func NextDecisionQuestion(agenda DecisionAgenda) (contract.IntentUnknown, bool) {
	decided := map[string]bool{}
	for _, decision := range agenda.Decisions {
		decided[decision.QuestionID] = true
	}
	for _, question := range agenda.Questions {
		if !decided[question.ID] {
			return question, true
		}
	}
	return contract.IntentUnknown{}, false
}

func ApplyMeaningDecision(frame MeaningFrame, decision contract.GuidanceDecision) (MeaningFrame, error) {
	frame = NormalizeMeaningFrame(frame)
	decision.QuestionID = strings.TrimSpace(decision.QuestionID)
	decision.Selected = strings.TrimSpace(decision.Selected)
	if decision.QuestionID == "" || decision.Selected == "" {
		return MeaningFrame{}, errors.New("meaning decision requires question id and selected value")
	}
	found := false
	remaining := make([]contract.IntentUnknown, 0, len(frame.Unknowns))
	for _, unknown := range frame.Unknowns {
		if unknown.ID == decision.QuestionID {
			found = true
			continue
		}
		remaining = append(remaining, unknown)
	}
	if !found {
		return MeaningFrame{}, fmt.Errorf("decision references unknown question %q", decision.QuestionID)
	}
	frame.Unknowns = remaining
	frame.Decisions = append(frame.Decisions, decision)
	switch decision.QuestionID {
	case "unknown-visible-outcome":
		frame.Goal = decision.Selected
		frame.ObservableOutcomes = append(frame.ObservableOutcomes, decision.Selected)
	case "unknown-boundary":
		frame = ApplyBoundarySelection(frame, decision.Selected, decision.QuestionID)
	case "unknown-privacy":
		frame.PrivacyBoundaries = append(frame.PrivacyBoundaries, decision.Selected)
	case "unknown-reversibility":
		frame.Reversibility = decision.Selected
	case "unknown-acceptance":
		frame.AcceptanceMode = decision.Selected
	}
	return NormalizeMeaningFrame(frame), nil
}

// ApplyBoundarySelection compiles a user-authored boundary into atomic scope
// restrictions and affirmative behavior requirements. The original wording is
// retained by the DecisionRecord; this function only creates the semantic view
// used for coverage and execution.
func ApplyBoundarySelection(frame MeaningFrame, selection, decisionID string) MeaningFrame {
	decisionID = strings.TrimSpace(decisionID)
	requirementIndex := 1
	usedIDs := make(map[string]bool, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		usedIDs[requirement.ID] = true
	}
	for _, unit := range splitBoundaryUnits(selection) {
		if isBoundaryRestriction(unit) {
			frame.NonGoals = append(frame.NonGoals, unit)
			continue
		}
		id := ""
		for id == "" {
			candidate := fmt.Sprintf("req-boundary-%03d", requirementIndex)
			requirementIndex++
			if !usedIDs[candidate] {
				id = candidate
				usedIDs[id] = true
			}
		}
		sourceRefs := []string{"source:user-request"}
		decisionIDs := []string(nil)
		if decisionID != "" {
			decisionIDs = append(decisionIDs, decisionID)
		}
		frame.Requirements = append(frame.Requirements, MeaningRequirement{
			ID: id, Description: unit,
			Semantics: contract.RequirementSemantics{
				Subject: "intended user", Trigger: "the requested capability is used", ObservableResult: unit,
			},
			SourceRefs: sourceRefs, DecisionIDs: decisionIDs,
		})
	}
	return NormalizeMeaningFrame(frame)
}

func splitBoundaryUnits(value string) []string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, ". ", ".\n")
	value = strings.NewReplacer(";", "\n", "\u3002", "\n", "\uff1b", "\n").Replace(value)
	parts := strings.Split(value, "\n")
	units := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(part), ".;"))
		if part != "" {
			units = append(units, part)
		}
	}
	return units
}

func isBoundaryRestriction(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	for _, prefix := range []string{
		"only ", "no ", "without ", "limit ", "limited to ", "restrict ", "restricted to ",
		"\u4ec5", "\u53ea", "\u65e0", "\u9650\u4e8e",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	for _, marker := range []string{
		"do not", "don't", "must not", "shall not", "should not", "never", "cannot", "can't",
		"forbidden", "prohibited", "not allowed",
		"\u4e0d\u8981", "\u4e0d\u5f97", "\u4e0d\u80fd", "\u4e0d\u5e94", "\u7981\u6b62", "\u4e0d\u5141\u8bb8", "\u4e0d\u6267\u884c",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func MeaningFrameSHA256(frame MeaningFrame) (string, error) {
	return contract.SHA256(NormalizeMeaningFrame(frame))
}

func ValidateSpecCheck(frame MeaningFrame, result SpecCheckResult) error {
	frame = NormalizeMeaningFrame(frame)
	hash, err := MeaningFrameSHA256(frame)
	if err != nil {
		return err
	}
	if result.Version != SpecCheckVersion || result.MeaningFrameSHA256 != hash {
		return errors.New("spec check is not bound to the current meaning frame")
	}
	if result.Verdict != SpecCheckPass && result.Verdict != SpecCheckNeedsInput && result.Verdict != SpecCheckBlocked {
		return fmt.Errorf("unsupported spec check verdict %q", result.Verdict)
	}
	knownClaims := map[string]bool{"goal": true, "non_goals": true, "privacy": true, "acceptance": true}
	for _, requirement := range frame.Requirements {
		knownClaims[requirement.ID] = true
	}
	knownSources := map[string]bool{"source:user-request": true}
	for _, source := range frame.EvidenceRefs {
		knownSources[source] = true
	}
	for _, decision := range frame.Decisions {
		knownSources["decision:"+decision.QuestionID] = true
	}
	for _, finding := range result.Findings {
		if strings.TrimSpace(finding.ID) == "" || strings.TrimSpace(finding.Summary) == "" || !knownClaims[finding.ClaimRef] || !knownSources[finding.SourceRef] {
			return fmt.Errorf("invalid spec finding %q", finding.ID)
		}
	}
	return nil
}

func CompileIntent(frame MeaningFrame, check SpecCheckResult) (contract.IntentDraft, error) {
	frame = NormalizeMeaningFrame(frame)
	if err := ValidateMeaningFrame(frame); err != nil {
		return contract.IntentDraft{}, err
	}
	if err := ValidateSpecCheck(frame, check); err != nil {
		return contract.IntentDraft{}, err
	}
	if check.Verdict != SpecCheckPass {
		return contract.IntentDraft{}, fmt.Errorf("spec check did not pass: %s", check.Verdict)
	}
	if hasHighImpactUnknown(frame.Unknowns) {
		return contract.IntentDraft{}, errors.New("high-impact meaning questions remain unresolved")
	}
	requirements := make([]contract.IntentRequirement, 0, len(frame.Requirements))
	for _, requirement := range frame.Requirements {
		description := requirement.Description
		if description == "" {
			description = requirement.Semantics.ObservableResult
		}
		requirements = append(requirements, contract.IntentRequirement{
			ID: requirement.ID, Description: description, Semantics: requirement.Semantics,
			SourceRefs: requirement.SourceRefs, DecisionIDs: requirement.DecisionIDs,
		})
	}
	return contract.NormalizeIntentDraft(contract.IntentDraft{
		Version: contract.Version, ID: frame.ID, RawRequest: frame.RawRequest, Goal: frame.Goal,
		ObservableOutcomes: frame.ObservableOutcomes, Requirements: requirements,
		NonGoals: frame.NonGoals, Unknowns: frame.Unknowns, Decisions: frame.Decisions,
		EvidenceRefs: frame.EvidenceRefs, ExplanationLevel: frame.ExplanationLevel,
	}), nil
}

func hasHighImpactUnknown(unknowns []contract.IntentUnknown) bool {
	for _, unknown := range unknowns {
		if unknown.Impact == contract.ImpactHigh {
			return true
		}
	}
	return false
}

func decisionQuestionPriority(id string) int {
	switch id {
	case "unknown-visible-outcome":
		return 1
	case "unknown-boundary":
		return 2
	case "unknown-privacy":
		return 3
	case "unknown-reversibility":
		return 4
	case "unknown-acceptance":
		return 5
	default:
		return 100
	}
}
