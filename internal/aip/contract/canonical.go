package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := writeCanonical(&out, value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func SHA256(v any) (string, error) {
	data, err := CanonicalJSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func writeCanonical(out *bytes.Buffer, value any) error {
	switch x := value.(type) {
	case nil:
		out.WriteString("null")
	case bool:
		if x {
			out.WriteString("true")
		} else {
			out.WriteString("false")
		}
	case json.Number:
		value, err := x.Float64()
		if err != nil {
			return fmt.Errorf("invalid canonical JSON number %q: %w", x, err)
		}
		// JSON numbers carry values, not source spelling. Re-encoding through a
		// float64 matches JSON.parse/JSON.stringify in the TypeScript line, so
		// 0.10 and 0.1 cannot produce different cross-runtime hashes.
		if value == 0 {
			out.WriteByte('0')
			break
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode canonical JSON number %q: %w", x, err)
		}
		out.Write(encoded)
	case string:
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(x); err != nil {
			return err
		}
		out.Write(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	case []any:
		out.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonical(out, item); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			if err := writeCanonical(out, key); err != nil {
				return err
			}
			out.WriteByte(':')
			if err := writeCanonical(out, x[key]); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	default:
		return fmt.Errorf("unsupported canonical JSON value %T", value)
	}
	return nil
}

func NormalizeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func NormalizeBrief(in IdeaBrief) IdeaBrief {
	in.Version = Version
	in.ID = strings.TrimSpace(in.ID)
	in.RawRequest = strings.TrimSpace(in.RawRequest)
	in.IntentSummary = strings.TrimSpace(in.IntentSummary)
	stateChangeRequired := true
	if in.StateChangeRequired != nil {
		stateChangeRequired = *in.StateChangeRequired
	}
	in.StateChangeRequired = &stateChangeRequired
	runRequired := stateChangeRequired
	if in.RunRequired != nil {
		runRequired = *in.RunRequired
	}
	in.RunRequired = &runRequired
	in.Requirements = NormalizeStrings(in.Requirements)
	in.NonGoals = NormalizeStrings(in.NonGoals)
	in.Unknowns = NormalizeStrings(in.Unknowns)
	in.EvidenceRefs = NormalizeStrings(in.EvidenceRefs)
	sort.Slice(in.Facts, func(i, j int) bool { return in.Facts[i].ID < in.Facts[j].ID })
	sort.Slice(in.Decisions, func(i, j int) bool { return in.Decisions[i].ID < in.Decisions[j].ID })
	return in
}

func NormalizeIntentDraft(in IntentDraft) IntentDraft {
	in.Version = Version
	in.ID = strings.TrimSpace(in.ID)
	in.RawRequest = strings.TrimSpace(in.RawRequest)
	in.Goal = strings.TrimSpace(in.Goal)
	in.ObservableOutcomes = NormalizeStrings(in.ObservableOutcomes)
	in.NonGoals = NormalizeStrings(in.NonGoals)
	in.Examples = NormalizeStrings(in.Examples)
	in.CounterExamples = NormalizeStrings(in.CounterExamples)
	in.EvidenceRefs = NormalizeStrings(in.EvidenceRefs)
	if in.ExplanationLevel == "" {
		in.ExplanationLevel = ExplanationGuided
	}
	for i := range in.Requirements {
		in.Requirements[i].ID = strings.TrimSpace(in.Requirements[i].ID)
		in.Requirements[i].Description = strings.TrimSpace(in.Requirements[i].Description)
		in.Requirements[i].Semantics = NormalizeRequirementSemantics(in.Requirements[i].Semantics)
		in.Requirements[i].SourceRefs = NormalizeStrings(in.Requirements[i].SourceRefs)
		in.Requirements[i].DecisionIDs = NormalizeStrings(in.Requirements[i].DecisionIDs)
	}
	sort.Slice(in.Requirements, func(i, j int) bool { return in.Requirements[i].ID < in.Requirements[j].ID })
	for i := range in.Unknowns {
		in.Unknowns[i].ID = strings.TrimSpace(in.Unknowns[i].ID)
		in.Unknowns[i].Question = strings.TrimSpace(in.Unknowns[i].Question)
		in.Unknowns[i].Reason = strings.TrimSpace(in.Unknowns[i].Reason)
		for j := range in.Unknowns[i].Options {
			in.Unknowns[i].Options[j].Label = strings.TrimSpace(in.Unknowns[i].Options[j].Label)
			in.Unknowns[i].Options[j].Outcome = strings.TrimSpace(in.Unknowns[i].Options[j].Outcome)
			in.Unknowns[i].Options[j].Tradeoff = strings.TrimSpace(in.Unknowns[i].Options[j].Tradeoff)
		}
		sort.SliceStable(in.Unknowns[i].Options, func(a, b int) bool {
			if in.Unknowns[i].Options[a].Recommended != in.Unknowns[i].Options[b].Recommended {
				return in.Unknowns[i].Options[a].Recommended
			}
			return in.Unknowns[i].Options[a].Label < in.Unknowns[i].Options[b].Label
		})
	}
	sort.Slice(in.Unknowns, func(i, j int) bool { return in.Unknowns[i].ID < in.Unknowns[j].ID })
	for i := range in.Decisions {
		in.Decisions[i].Version = Version
		in.Decisions[i].IntentID = strings.TrimSpace(in.Decisions[i].IntentID)
		in.Decisions[i].QuestionID = strings.TrimSpace(in.Decisions[i].QuestionID)
		in.Decisions[i].Selected = strings.TrimSpace(in.Decisions[i].Selected)
		in.Decisions[i].Source = strings.TrimSpace(in.Decisions[i].Source)
		in.Decisions[i].Rationale = strings.TrimSpace(in.Decisions[i].Rationale)
		in.Decisions[i].Outcome = strings.TrimSpace(in.Decisions[i].Outcome)
		in.Decisions[i].Tradeoff = strings.TrimSpace(in.Decisions[i].Tradeoff)
		in.Decisions[i].Risk = strings.TrimSpace(in.Decisions[i].Risk)
		in.Decisions[i].Reversibility = strings.TrimSpace(in.Decisions[i].Reversibility)
		in.Decisions[i].EvidenceRefs = NormalizeStrings(in.Decisions[i].EvidenceRefs)
		for j := range in.Decisions[i].Alternatives {
			in.Decisions[i].Alternatives[j].Label = strings.TrimSpace(in.Decisions[i].Alternatives[j].Label)
			in.Decisions[i].Alternatives[j].Outcome = strings.TrimSpace(in.Decisions[i].Alternatives[j].Outcome)
			in.Decisions[i].Alternatives[j].Tradeoff = strings.TrimSpace(in.Decisions[i].Alternatives[j].Tradeoff)
		}
		sort.SliceStable(in.Decisions[i].Alternatives, func(a, b int) bool {
			return in.Decisions[i].Alternatives[a].Label < in.Decisions[i].Alternatives[b].Label
		})
	}
	sort.Slice(in.Decisions, func(i, j int) bool { return in.Decisions[i].QuestionID < in.Decisions[j].QuestionID })
	return in
}

func NormalizeAcceptanceBundle(in AcceptanceBundle) AcceptanceBundle {
	in.Version = Version
	in.IntentID = strings.TrimSpace(in.IntentID)
	in.IntentSHA256 = strings.TrimSpace(in.IntentSHA256)
	in.ScopeSHA256 = strings.TrimSpace(in.ScopeSHA256)
	in.PublicTestSHA256 = strings.TrimSpace(in.PublicTestSHA256)
	in.HiddenOverlaySHA256 = strings.TrimSpace(in.HiddenOverlaySHA256)
	for i := range in.Criteria {
		in.Criteria[i].ID = strings.TrimSpace(in.Criteria[i].ID)
		in.Criteria[i].RequirementIDs = NormalizeStrings(in.Criteria[i].RequirementIDs)
		in.Criteria[i].Kind = strings.TrimSpace(in.Criteria[i].Kind)
		in.Criteria[i].CommandID = strings.TrimSpace(in.Criteria[i].CommandID)
		in.Criteria[i].Description = strings.TrimSpace(in.Criteria[i].Description)
		in.Criteria[i].Expected = strings.TrimSpace(in.Criteria[i].Expected)
		in.Criteria[i].EvidenceRefs = NormalizeStrings(in.Criteria[i].EvidenceRefs)
	}
	sort.Slice(in.Criteria, func(i, j int) bool { return in.Criteria[i].ID < in.Criteria[j].ID })
	for i := range in.BehaviorCases {
		in.BehaviorCases[i] = NormalizeBehaviorCase(in.BehaviorCases[i])
	}
	sort.Slice(in.BehaviorCases, func(i, j int) bool { return in.BehaviorCases[i].ID < in.BehaviorCases[j].ID })
	for i := range in.InteractionCases {
		in.InteractionCases[i] = NormalizeInteractionCase(in.InteractionCases[i])
	}
	for i := range in.ObservationPlans {
		in.ObservationPlans[i] = NormalizeObservationPlan(in.ObservationPlans[i])
	}
	sort.Slice(in.InteractionCases, func(i, j int) bool { return in.InteractionCases[i].ID < in.InteractionCases[j].ID })
	sort.Slice(in.ObservationPlans, func(i, j int) bool { return in.ObservationPlans[i].ID < in.ObservationPlans[j].ID })
	return in
}

func NormalizeScope(in ScopeProposal) ScopeProposal {
	in.Version = Version
	in.ReadPaths = NormalizeStrings(in.ReadPaths)
	in.WritePaths = NormalizeStrings(in.WritePaths)
	in.CreatePaths = NormalizeStrings(in.CreatePaths)
	in.CommandIDs = NormalizeStrings(in.CommandIDs)
	in.RiskFacts.AffectedPaths = NormalizeStrings(in.RiskFacts.AffectedPaths)
	in.RiskFacts.AffectedPathCount = len(in.RiskFacts.AffectedPaths)
	in.RiskFacts.NetworkDestinations = NormalizeStrings(in.RiskFacts.NetworkDestinations)
	in.RiskFacts.ExternalSideEffects = NormalizeStrings(in.RiskFacts.ExternalSideEffects)
	in.RiskFacts.VersionControl = strings.TrimSpace(in.RiskFacts.VersionControl)
	in.RiskFacts.Reversibility = strings.TrimSpace(in.RiskFacts.Reversibility)
	in.RiskFacts.Persistence = strings.TrimSpace(in.RiskFacts.Persistence)
	in.RiskFacts.ResourceCost.Currency = strings.TrimSpace(in.RiskFacts.ResourceCost.Currency)
	in.EvidenceRefs = NormalizeStrings(in.EvidenceRefs)
	in.BlockedReasons = NormalizeStrings(in.BlockedReasons)
	return in
}

func NormalizeAuthorityEnvelope(in AuthorityEnvelope) AuthorityEnvelope {
	in.Version = Version
	if in.Profile == "" {
		in.Profile = AuthorityProfileAutomatic
	}
	in.Capabilities = normalizeAuthorityCapabilities(in.Capabilities)
	for index := range in.Inputs {
		in.Inputs[index].ID = strings.TrimSpace(in.Inputs[index].ID)
		in.Inputs[index].LocalPath = strings.TrimSpace(in.Inputs[index].LocalPath)
		in.Inputs[index].ResourceURI = strings.TrimSpace(in.Inputs[index].ResourceURI)
		in.Inputs[index].DisplayName = strings.TrimSpace(in.Inputs[index].DisplayName)
		in.Inputs[index].Capabilities = normalizeAuthorityCapabilities(in.Inputs[index].Capabilities)
	}
	sort.Slice(in.Inputs, func(i, j int) bool {
		left := in.Inputs[i].ID + "\x00" + in.Inputs[i].LocalPath + "\x00" + in.Inputs[i].ResourceURI
		right := in.Inputs[j].ID + "\x00" + in.Inputs[j].LocalPath + "\x00" + in.Inputs[j].ResourceURI
		return left < right
	})
	in.ProjectRoot = strings.TrimSpace(in.ProjectRoot)
	in.ReadRoots = NormalizeStrings(in.ReadRoots)
	in.WriteRoots = NormalizeStrings(in.WriteRoots)
	in.CreateRoots = NormalizeStrings(in.CreateRoots)
	in.DeniedRoots = NormalizeStrings(in.DeniedRoots)
	in.Permissions = NormalizeStrings(in.Permissions)
	in.RiskBounds = NormalizeStrings(in.RiskBounds)
	return in
}

func normalizeAuthorityCapabilities(values []AuthorityCapability) []AuthorityCapability {
	seen := make(map[AuthorityCapability]struct{}, len(values))
	result := make([]AuthorityCapability, 0, len(values))
	for _, value := range values {
		value = AuthorityCapability(strings.TrimSpace(string(value)))
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}

func HasAuthorityCapability(values []AuthorityCapability, capability AuthorityCapability) bool {
	for _, value := range values {
		if value == capability {
			return true
		}
	}
	return false
}

func NormalizeMethodScopeProposal(in MethodScopeProposal) MethodScopeProposal {
	in.ReadPaths = NormalizeStrings(in.ReadPaths)
	in.WritePaths = NormalizeStrings(in.WritePaths)
	in.CreatePaths = NormalizeStrings(in.CreatePaths)
	in.CommandIDs = NormalizeStrings(in.CommandIDs)
	in.VerificationCommands = NormalizeStrings(in.VerificationCommands)
	in.Reason = strings.TrimSpace(in.Reason)
	return in
}

func NormalizeProgram(in Program) Program {
	in.Version = Version
	in.NonGoals = NormalizeStrings(in.NonGoals)
	sort.Slice(in.Requirements, func(i, j int) bool { return in.Requirements[i].ID < in.Requirements[j].ID })
	for i := range in.Capabilities {
		in.Capabilities[i].ReadPaths = NormalizeStrings(in.Capabilities[i].ReadPaths)
		in.Capabilities[i].WritePaths = NormalizeStrings(in.Capabilities[i].WritePaths)
		in.Capabilities[i].CreatePaths = NormalizeStrings(in.Capabilities[i].CreatePaths)
		in.Capabilities[i].CommandIDs = NormalizeStrings(in.Capabilities[i].CommandIDs)
	}
	sort.Slice(in.Capabilities, func(i, j int) bool { return in.Capabilities[i].ID < in.Capabilities[j].ID })
	for i := range in.Tasks {
		in.Tasks[i].DependsOn = NormalizeStrings(in.Tasks[i].DependsOn)
		in.Tasks[i].RequirementIDs = NormalizeStrings(in.Tasks[i].RequirementIDs)
	}
	sort.Slice(in.Tasks, func(i, j int) bool { return in.Tasks[i].ID < in.Tasks[j].ID })
	for i := range in.Assertions {
		in.Assertions[i].RequirementIDs = NormalizeStrings(in.Assertions[i].RequirementIDs)
	}
	sort.Slice(in.Assertions, func(i, j int) bool { return in.Assertions[i].ID < in.Assertions[j].ID })
	return in
}
