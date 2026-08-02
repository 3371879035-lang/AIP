package semantic

import (
	"fmt"
	"sort"

	"reasonix/internal/aip/contract"
)

const SemanticHashVersion = "aip.semantic-hash/v2"

type semanticRequirement struct {
	ID          string                        `json:"id"`
	Description string                        `json:"description,omitempty"`
	Semantics   contract.RequirementSemantics `json:"semantics,omitempty"`
	NonGoals    []string                      `json:"non_goals,omitempty"`
}

type semanticBehavior struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Kind           string   `json:"kind"`
	Given          string   `json:"given"`
	When           string   `json:"when"`
	Then           string   `json:"then"`
}

type semanticAssertion struct {
	ID             string   `json:"id"`
	RequirementIDs []string `json:"requirement_ids"`
	Mode           string   `json:"mode"`
	Description    string   `json:"description"`
	CommandID      string   `json:"command_id,omitempty"`
	Expected       string   `json:"expected"`
	BehaviorIDs    []string `json:"behavior_ids"`
}

type semanticAction struct {
	Kind       InteractionActionKind `json:"kind"`
	Selector   InteractionSelector   `json:"selector,omitempty"`
	Path       string                `json:"path,omitempty"`
	Value      string                `json:"value,omitempty"`
	Key        string                `json:"key,omitempty"`
	WaitMillis int                   `json:"wait_millis,omitempty"`
}

type semanticInteractionAssertion struct {
	Kind     InteractionAssertionKind `json:"kind"`
	Selector InteractionSelector      `json:"selector"`
	Property string                   `json:"property,omitempty"`
	Expected string                   `json:"expected,omitempty"`
}

type semanticInteraction struct {
	ID             string                         `json:"id"`
	RequirementIDs []string                       `json:"requirement_ids"`
	BehaviorIDs    []string                       `json:"behavior_ids"`
	PlanID         string                         `json:"plan_id"`
	Actions        []semanticAction               `json:"actions"`
	Assertions     []semanticInteractionAssertion `json:"assertions"`
}

type semanticObservationPlan struct {
	ID             string            `json:"id"`
	Target         InteractionTarget `json:"target"`
	StartCommandID string            `json:"start_command_id"`
	CaseIDs        []string          `json:"case_ids"`
	ManualFallback bool              `json:"manual_fallback"`
}

type semanticRepositoryChange struct {
	TargetBehavior []string `json:"target_behavior"`
	AllowedPaths   []string `json:"allowed_paths,omitempty"`
	ReadPaths      []string `json:"read_paths,omitempty"`
	WritePaths     []string `json:"write_paths,omitempty"`
	CreatePaths    []string `json:"create_paths,omitempty"`
	ForbiddenPaths []string `json:"forbidden_paths"`
	Effects        []string `json:"effects"`
}

// semanticProjection removes authoring provenance and alpha-renames internal
// references without changing the auditable Program. Observable API names,
// paths, commands, selectors, values, and action order remain semantic.
func semanticProjection(p Program) (any, error) {
	p = Normalize(p)

	requirementKeys := make(map[string]string, len(p.Requirement.Requirements))
	for _, item := range p.Requirement.Requirements {
		description := item.Description
		if !item.Semantics.Empty() {
			description = ""
		}
		key, err := contract.SHA256(struct {
			Description string                        `json:"description,omitempty"`
			Semantics   contract.RequirementSemantics `json:"semantics,omitempty"`
			NonGoals    []string                      `json:"non_goals,omitempty"`
		}{description, item.Semantics, item.NonGoals})
		if err != nil {
			return nil, err
		}
		requirementKeys[item.ID] = key
	}
	requirementIDs := canonicalLabels(requirementKeys, "requirement")
	requirements := make([]semanticRequirement, 0, len(p.Requirement.Requirements))
	for _, item := range p.Requirement.Requirements {
		description := item.Description
		if !item.Semantics.Empty() {
			description = ""
		}
		requirements = append(requirements, semanticRequirement{
			ID: requirementIDs[item.ID], Description: description, Semantics: item.Semantics, NonGoals: item.NonGoals,
		})
	}
	sortByCanonicalJSON(requirements)

	behaviorKeys := make(map[string]string, len(p.Acceptance.Cases))
	behaviorRequirements := make(map[string][]string, len(p.Acceptance.Cases))
	for _, item := range p.Acceptance.Cases {
		refs, err := remapIDs(item.RequirementIDs, requirementIDs, "requirement")
		if err != nil {
			return nil, err
		}
		behaviorRequirements[item.ID] = refs
		key, err := contract.SHA256(struct {
			RequirementIDs []string `json:"requirement_ids"`
			Kind           string   `json:"kind"`
			Given          string   `json:"given"`
			When           string   `json:"when"`
			Then           string   `json:"then"`
		}{refs, item.Kind, item.Given, item.When, item.Then})
		if err != nil {
			return nil, err
		}
		behaviorKeys[item.ID] = key
	}
	behaviorIDs := canonicalLabels(behaviorKeys, "behavior")
	behaviors := make([]semanticBehavior, 0, len(p.Acceptance.Cases))
	for _, item := range p.Acceptance.Cases {
		behaviors = append(behaviors, semanticBehavior{
			ID: behaviorIDs[item.ID], RequirementIDs: behaviorRequirements[item.ID],
			Kind: item.Kind, Given: item.Given, When: item.When, Then: item.Then,
		})
	}
	sortByCanonicalJSON(behaviors)

	assertionKeys := make(map[string]string, len(p.Acceptance.Assertions))
	assertions := make([]semanticAssertion, 0, len(p.Acceptance.Assertions))
	for _, item := range p.Acceptance.Assertions {
		requirementRefs, err := remapIDs(item.RequirementIDs, requirementIDs, "requirement")
		if err != nil {
			return nil, err
		}
		behaviorRefs, err := remapIDs(item.BehaviorIDs, behaviorIDs, "behavior")
		if err != nil {
			return nil, err
		}
		meaning := semanticAssertion{
			RequirementIDs: requirementRefs, Mode: item.Mode, Description: item.Description,
			CommandID: item.CommandID, Expected: item.Expected, BehaviorIDs: behaviorRefs,
		}
		key, err := contract.SHA256(meaning)
		if err != nil {
			return nil, err
		}
		assertionKeys[item.ID] = key
		assertions = append(assertions, meaning)
	}
	assertionIDs := canonicalLabels(assertionKeys, "assertion")
	for index, item := range p.Acceptance.Assertions {
		assertions[index].ID = assertionIDs[item.ID]
	}
	sortByCanonicalJSON(assertions)

	interactionKeys := make(map[string]string, len(p.Acceptance.InteractionCases))
	interactionParts := make(map[string]semanticInteraction, len(p.Acceptance.InteractionCases))
	for _, item := range p.Acceptance.InteractionCases {
		requirementRefs, err := remapIDs(item.RequirementIDs, requirementIDs, "requirement")
		if err != nil {
			return nil, err
		}
		behaviorRefs, err := remapIDs(item.BehaviorIDs, behaviorIDs, "behavior")
		if err != nil {
			return nil, err
		}
		meaning := semanticInteraction{RequirementIDs: requirementRefs, BehaviorIDs: behaviorRefs}
		for _, action := range item.Actions {
			meaning.Actions = append(meaning.Actions, semanticAction{
				Kind: action.Kind, Selector: action.Selector, Path: action.Path,
				Value: action.Value, Key: action.Key, WaitMillis: action.WaitMillis,
			})
		}
		for _, assertion := range item.Assertions {
			meaning.Assertions = append(meaning.Assertions, semanticInteractionAssertion{
				Kind: assertion.Kind, Selector: assertion.Selector,
				Property: assertion.Property, Expected: assertion.Expected,
			})
		}
		key, err := contract.SHA256(meaning)
		if err != nil {
			return nil, err
		}
		interactionKeys[item.ID] = key
		interactionParts[item.ID] = meaning
	}
	interactionIDs := canonicalLabels(interactionKeys, "interaction")

	planKeys := make(map[string]string, len(p.Acceptance.ObservationPlans))
	planCases := make(map[string][]string, len(p.Acceptance.ObservationPlans))
	for _, item := range p.Acceptance.ObservationPlans {
		caseRefs, err := remapIDs(item.CaseIDs, interactionIDs, "interaction")
		if err != nil {
			return nil, err
		}
		planCases[item.ID] = caseRefs
		key, err := contract.SHA256(struct {
			Target         InteractionTarget `json:"target"`
			StartCommandID string            `json:"start_command_id"`
			CaseIDs        []string          `json:"case_ids"`
			ManualFallback bool              `json:"manual_fallback"`
		}{item.Target, item.StartCommandID, caseRefs, item.ManualFallback})
		if err != nil {
			return nil, err
		}
		planKeys[item.ID] = key
	}
	planIDs := canonicalLabels(planKeys, "observation")
	interactions := make([]semanticInteraction, 0, len(p.Acceptance.InteractionCases))
	for _, item := range p.Acceptance.InteractionCases {
		meaning := interactionParts[item.ID]
		meaning.ID = interactionIDs[item.ID]
		meaning.PlanID = planIDs[item.PlanID]
		interactions = append(interactions, meaning)
	}
	sortByCanonicalJSON(interactions)
	plans := make([]semanticObservationPlan, 0, len(p.Acceptance.ObservationPlans))
	for _, item := range p.Acceptance.ObservationPlans {
		plans = append(plans, semanticObservationPlan{
			ID: planIDs[item.ID], Target: item.Target, StartCommandID: item.StartCommandID,
			CaseIDs: planCases[item.ID], ManualFallback: item.ManualFallback,
		})
	}
	sortByCanonicalJSON(plans)

	repository := make([]semanticRepositoryChange, 0, len(p.Implementation.Repository))
	for _, item := range p.Implementation.Repository {
		targets, err := remapIDs(item.TargetBehavior, requirementIDs, "requirement")
		if err != nil {
			return nil, err
		}
		repository = append(repository, semanticRepositoryChange{
			TargetBehavior: targets, AllowedPaths: item.AllowedPaths, ReadPaths: item.ReadPaths,
			WritePaths: item.WritePaths, CreatePaths: item.CreatePaths,
			ForbiddenPaths: item.ForbiddenPaths, Effects: item.Effects,
		})
	}
	sortByCanonicalJSON(repository)

	return struct {
		Version       string `json:"semantic_hash_version"`
		Specification struct {
			Requirements []semanticRequirement `json:"requirements"`
			NonGoals     []string              `json:"non_goals"`
			Unknowns     []string              `json:"unknowns"`
		} `json:"specification"`
		Acceptance struct {
			Cases               []semanticBehavior        `json:"cases"`
			Assertions          []semanticAssertion       `json:"assertions"`
			InteractionCases    []semanticInteraction     `json:"interaction_cases,omitempty"`
			ObservationPlans    []semanticObservationPlan `json:"observation_plans,omitempty"`
			PublicTestSHA256    string                    `json:"public_test_sha256,omitempty"`
			HiddenOverlaySHA256 string                    `json:"hidden_overlay_sha256,omitempty"`
		} `json:"acceptance"`
		Implementation struct {
			Kind          string                     `json:"kind"`
			PureFunctions []PureFunction             `json:"pure_functions,omitempty"`
			Repository    []semanticRepositoryChange `json:"repository_changes,omitempty"`
		} `json:"implementation"`
		Execution []TaskNode `json:"execution"`
	}{
		Version: SemanticHashVersion,
		Specification: struct {
			Requirements []semanticRequirement `json:"requirements"`
			NonGoals     []string              `json:"non_goals"`
			Unknowns     []string              `json:"unknowns"`
		}{requirements, p.Requirement.NonGoals, p.Requirement.Unknowns},
		Acceptance: struct {
			Cases               []semanticBehavior        `json:"cases"`
			Assertions          []semanticAssertion       `json:"assertions"`
			InteractionCases    []semanticInteraction     `json:"interaction_cases,omitempty"`
			ObservationPlans    []semanticObservationPlan `json:"observation_plans,omitempty"`
			PublicTestSHA256    string                    `json:"public_test_sha256,omitempty"`
			HiddenOverlaySHA256 string                    `json:"hidden_overlay_sha256,omitempty"`
		}{behaviors, assertions, interactions, plans, p.Acceptance.PublicTestSHA256, p.Acceptance.HiddenOverlaySHA256},
		Implementation: struct {
			Kind          string                     `json:"kind"`
			PureFunctions []PureFunction             `json:"pure_functions,omitempty"`
			Repository    []semanticRepositoryChange `json:"repository_changes,omitempty"`
		}{p.Implementation.Kind, p.Implementation.PureFunctions, repository},
		Execution: p.Execution,
	}, nil
}

func canonicalLabels(keys map[string]string, prefix string) map[string]string {
	unique := map[string]struct{}{}
	for _, key := range keys {
		unique[key] = struct{}{}
	}
	ordered := make([]string, 0, len(unique))
	for key := range unique {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	labelsByKey := make(map[string]string, len(ordered))
	for index, key := range ordered {
		labelsByKey[key] = fmt.Sprintf("%s-%03d", prefix, index+1)
	}
	result := make(map[string]string, len(keys))
	for id, key := range keys {
		result[id] = labelsByKey[key]
	}
	return result
}

func remapIDs(ids []string, labels map[string]string, kind string) ([]string, error) {
	result := make([]string, 0, len(ids))
	for _, id := range ids {
		label, ok := labels[id]
		if !ok {
			return nil, fmt.Errorf("unknown %s reference %q", kind, id)
		}
		result = append(result, label)
	}
	sort.Strings(result)
	return result, nil
}

func sortByCanonicalJSON[T any](values []T) {
	sort.SliceStable(values, func(i, j int) bool {
		left, _ := contract.CanonicalJSON(values[i])
		right, _ := contract.CanonicalJSON(values[j])
		return string(left) < string(right)
	})
}
