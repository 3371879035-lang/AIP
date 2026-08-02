// Package reflectionfixture supplies deterministic Reflector responses for
// controlled runtime tests. Production runs never use this package.
package reflectionfixture

import "encoding/json"

func PreJSON(capabilityKey string) string {
	return mustJSON(map[string]any{
		"feasibility": []map[string]any{{"category": "direct", "claim": "the bounded fixture behavior can be implemented", "basis": "the fixture has a trusted command and exact file scope"}},
		"decisions": []map[string]any{{
			"id": "fixture-decision", "choice": "use the bounded fixture contract", "why": "it isolates the requested behavior",
			"basis": []string{"project-inspection"}, "benefits": []string{"deterministic evidence"}, "drawbacks": []string{"not evidence of broad production generalization"},
			"risks": []string{"a hidden edge may remain"}, "mitigations": []string{"run frozen public and hidden checks"}, "reversibility": "discard the isolated workspace",
			"can_do": []string{"modify the approved fixture file"}, "cannot_do": []string{"claim behavior outside the fixture"}, "unknowns": []string{"performance on unrelated repositories"},
		}},
		"research": []any{}, "research_skip_reason": "controlled local fixture with no changing external fact or dependency decision",
		"forecast": map[string]any{
			"capability_key": capabilityKey, "model": "runtime-owned", "low": 0.7, "high": 0.95,
			"basis": []string{"deterministic fixture"}, "assumptions": []string{"trusted verification remains available"},
			"failure_factors": []string{"unexpected harness boundary"}, "recorded_before_run": true,
		},
		"implemented": []any{}, "not_implemented": []any{}, "residual_risks": []any{}, "manual_checks": []any{}, "evidence_refs": []any{},
	})
}

func PostJSON() string {
	return mustJSON(map[string]any{
		"feasibility": []any{}, "decisions": []any{}, "research": []any{}, "research_skip_reason": "", "forecast": map[string]any{},
		"implemented":     []string{"the frozen fixture behavior has harness evidence"},
		"not_implemented": []string{"no claim is made beyond the controlled fixture"},
		"residual_risks":  []string{"real repository generalization remains unproven"},
		"manual_checks":   []string{"review the isolated diff before writeback"},
		"evidence_refs":   []string{"verification-receipt.json"},
	})
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(data)
}
