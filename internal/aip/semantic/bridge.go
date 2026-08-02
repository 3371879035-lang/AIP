package semantic

import (
	"fmt"

	"reasonix/internal/aip/contract"
)

// FromContract imports the existing v0.8 contract only when it already
// contains explicit behavior cases. It never turns a generic "command passed"
// criterion into a made-up behavior specification.
func FromContract(intent contract.IntentDraft, cases []BehaviorCase, assertions []Acceptance, implementation Implementation) (CompileResult, error) {
	return fromContract(intent, cases, assertions, nil, nil, implementation, "", "")
}

func fromContract(intent contract.IntentDraft, cases []BehaviorCase, assertions []Acceptance, interactions []InteractionCase, observations []ObservationPlan, implementation Implementation, publicTestSHA256, hiddenOverlaySHA256 string) (CompileResult, error) {
	source := SourceRecord{RawRequest: intent.RawRequest, Evidence: intent.EvidenceRefs, ExplanationLevel: string(intent.ExplanationLevel)}
	for _, item := range intent.Decisions {
		decision := DecisionRecord{
			ID: item.QuestionID, Question: item.QuestionID, Selected: item.Selected,
			Source: item.Source, Rationale: item.Rationale, Outcome: item.Outcome,
			Tradeoff: item.Tradeoff, Risk: item.Risk, Reversibility: item.Reversibility,
			Evidence: item.EvidenceRefs,
		}
		for _, alternative := range item.Alternatives {
			decision.Alternatives = append(decision.Alternatives, DecisionAlternative{Label: alternative.Label, Outcome: alternative.Outcome, Tradeoff: alternative.Tradeoff})
		}
		source.Decisions = append(source.Decisions, decision)
	}
	requirements := RequirementRevision{ID: intent.ID + "-requirements", Version: 1, Status: Frozen, Source: source, NonGoals: intent.NonGoals}
	for _, item := range intent.Requirements {
		decisionIDs := make([]string, 0, len(intent.Decisions))
		for _, decision := range intent.Decisions {
			decisionIDs = append(decisionIDs, decision.QuestionID)
		}
		requirements.Requirements = append(requirements.Requirements, Requirement{
			ID: item.ID, Description: item.Description, Semantics: item.Semantics,
			SourceRefs: append([]string{"source:user-request"}, item.SourceRefs...), DecisionIDs: append(decisionIDs, item.DecisionIDs...),
		})
	}
	for _, unknown := range intent.Unknowns {
		if unknown.Impact == contract.ImpactHigh {
			requirements.Unknowns = append(requirements.Unknowns, unknown.Question)
		}
	}
	acceptance := AcceptanceRevision{
		ID: intent.ID + "-acceptance", RequirementRevisionID: requirements.ID, Status: Frozen,
		Cases: cases, Assertions: assertions, InteractionCases: interactions, ObservationPlans: observations,
		PublicTestSHA256: publicTestSHA256, HiddenOverlaySHA256: hiddenOverlaySHA256,
	}
	return Compile(requirements, acceptance, implementation)
}

// FromAcceptanceBundle is the safe migration path for the native runtime. A
// generic command criterion is intentionally insufficient to form a language
// program; explicit behavior cases must already exist.
func FromAcceptanceBundle(intent contract.IntentDraft, bundle contract.AcceptanceBundle, implementation Implementation) (CompileResult, error) {
	if len(bundle.BehaviorCases) == 0 {
		return CompileResult{}, fmt.Errorf("acceptance bundle has no explicit behavior cases")
	}
	cases := make([]BehaviorCase, 0, len(bundle.BehaviorCases))
	for _, item := range bundle.BehaviorCases {
		cases = append(cases, BehaviorCase{ID: item.ID, RequirementIDs: item.RequirementIDs, Kind: string(item.Kind), Given: item.Given, When: item.When, Then: item.Then})
	}
	assertions := make([]Acceptance, 0, len(bundle.Criteria))
	for _, item := range bundle.Criteria {
		assertions = append(assertions, Acceptance{ID: item.ID, RequirementIDs: item.RequirementIDs, Mode: item.Kind, Description: item.Description, CommandID: item.CommandID, Expected: item.Expected, BehaviorIDs: behaviorIDsForRequirement(cases, item.RequirementIDs), EvidenceRefs: item.EvidenceRefs})
	}
	interactions, observations := InteractionsFromContract(bundle.InteractionCases, bundle.ObservationPlans)
	return fromContract(intent, cases, assertions, interactions, observations, implementation, bundle.PublicTestSHA256, bundle.HiddenOverlaySHA256)
}

// InteractionsFromContract converts the wire contract into the canonical
// semantic types used by runtime observers. The conversion grants no runtime
// authority; trusted start commands are supplied separately by the Harness.
func InteractionsFromContract(contractCases []contract.InteractionCase, contractPlans []contract.ObservationPlan) ([]InteractionCase, []ObservationPlan) {
	interactions := make([]InteractionCase, 0, len(contractCases))
	for _, item := range contractCases {
		actions := make([]InteractionAction, 0, len(item.Actions))
		for _, action := range item.Actions {
			actions = append(actions, InteractionAction{
				ID: action.ID, Kind: InteractionActionKind(action.Kind), Selector: interactionSelectorFromContract(action.Selector),
				Path: action.Path, Value: action.Value, Key: action.Key, WaitMillis: action.WaitMillis,
			})
		}
		interactionAssertions := make([]InteractionAssertion, 0, len(item.Assertions))
		for _, assertion := range item.Assertions {
			interactionAssertions = append(interactionAssertions, InteractionAssertion{
				ID: assertion.ID, Kind: InteractionAssertionKind(assertion.Kind), Selector: interactionSelectorFromContract(assertion.Selector),
				Property: assertion.Property, Expected: assertion.Expected,
			})
		}
		interactions = append(interactions, InteractionCase{
			ID: item.ID, RequirementIDs: item.RequirementIDs, BehaviorIDs: item.BehaviorIDs, PlanID: item.PlanID,
			Actions: actions, Assertions: interactionAssertions,
		})
	}
	observations := make([]ObservationPlan, 0, len(contractPlans))
	for _, item := range contractPlans {
		observations = append(observations, ObservationPlan{
			ID: item.ID, Target: InteractionTarget(item.Target), StartCommandID: item.StartCommandID,
			CaseIDs: item.CaseIDs, ManualFallback: item.ManualFallback,
		})
	}
	return interactions, observations
}

func interactionSelectorFromContract(in contract.InteractionSelector) InteractionSelector {
	return InteractionSelector{AutomationID: in.AutomationID, TestID: in.TestID, Role: in.Role, Name: in.Name}
}

// ValidateContractInteractions applies the Canonical Program's interaction
// rules before a verifier candidate is allowed to become a frozen plan.
func ValidateContractInteractions(requirements []contract.Requirement, behaviors []contract.BehaviorCase, interactions []contract.InteractionCase, plans []contract.ObservationPlan) error {
	convertedCases, convertedPlans := InteractionsFromContract(interactions, plans)
	knownRequirements := make(map[string]bool, len(requirements))
	for _, requirement := range requirements {
		knownRequirements[requirement.ID] = true
	}
	knownBehaviors := make(map[string]bool, len(behaviors))
	for _, behavior := range behaviors {
		knownBehaviors[behavior.ID] = true
	}
	return validateInteractions(AcceptanceRevision{InteractionCases: convertedCases, ObservationPlans: convertedPlans}, knownRequirements, knownBehaviors)
}

func behaviorIDsForRequirement(cases []BehaviorCase, requirementIDs []string) []string {
	wanted := map[string]struct{}{}
	for _, id := range requirementIDs {
		wanted[id] = struct{}{}
	}
	ids := []string{}
	for _, item := range cases {
		for _, id := range item.RequirementIDs {
			if _, ok := wanted[id]; ok {
				ids = append(ids, item.ID)
				break
			}
		}
	}
	return ids
}
