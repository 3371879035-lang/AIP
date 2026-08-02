package semantic

import (
	"strings"
	"testing"
)

func interactionInput() (RequirementRevision, AcceptanceRevision, Implementation) {
	r, a, i := validInput()
	a.InteractionCases = []InteractionCase{
		{
			ID: "login-feedback", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"positive"}, PlanID: "web-plan",
			Actions: []InteractionAction{
				{ID: "open", Kind: ActionNavigate, Path: "/login"},
				{ID: "submit", Kind: ActionClick, Selector: InteractionSelector{Role: "button", Name: "Sign in"}},
			},
			Assertions: []InteractionAssertion{{ID: "feedback", Kind: AssertionContains, Selector: InteractionSelector{Role: "alert"}, Property: "text", Expected: "required"}},
		},
	}
	a.ObservationPlans = []ObservationPlan{{ID: "web-plan", Target: TargetWeb, StartCommandID: "serve", CaseIDs: []string{"login-feedback"}, ManualFallback: true}}
	return r, a, i
}

func TestCompileInteractionSemanticsAreDeterministicAndObservable(t *testing.T) {
	r, a, i := interactionInput()
	one, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	two, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if one.SemanticSHA256 != two.SemanticSHA256 || one.GraphSHA256 != two.GraphSHA256 {
		t.Fatalf("interaction compile is not deterministic: %+v vs %+v", one, two)
	}
	foundObserve := false
	for _, node := range one.Program.Execution {
		if node.Kind == "observe" {
			foundObserve = true
		}
	}
	if !foundObserve {
		t.Fatal("interaction program has no observe execution node")
	}

	a.InteractionCases[0].Assertions[0].Expected = "invalid credentials"
	changed, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if changed.SemanticSHA256 == one.SemanticSHA256 {
		t.Fatal("changing an observable assertion did not change the semantic hash")
	}
}

func TestCompileInteractionActionOrderChangesSemanticHash(t *testing.T) {
	r, a, i := interactionInput()
	a.InteractionCases[0].Actions = []InteractionAction{
		{ID: "open", Kind: ActionNavigate, Path: "/login"},
		{ID: "wait", Kind: ActionWait, WaitMillis: 10},
		{ID: "submit", Kind: ActionClick, Selector: InteractionSelector{Role: "button", Name: "Sign in"}},
	}
	one, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	a.InteractionCases[0].Actions[1], a.InteractionCases[0].Actions[2] = a.InteractionCases[0].Actions[2], a.InteractionCases[0].Actions[1]
	two, err := Compile(r, a, i)
	if err != nil {
		t.Fatal(err)
	}
	if one.SemanticSHA256 == two.SemanticSHA256 {
		t.Fatal("different executable action order produced the same semantic hash")
	}
}

func TestCompileRejectsWebInteractionThatNavigatesAfterStatefulAction(t *testing.T) {
	r, a, i := interactionInput()
	a.InteractionCases[0].Actions[0], a.InteractionCases[0].Actions[1] = a.InteractionCases[0].Actions[1], a.InteractionCases[0].Actions[0]
	_, err := Compile(r, a, i)
	if err == nil || !strings.Contains(err.Error(), "begin with navigate") {
		t.Fatalf("web interaction accepted stateful actions before navigation: %v", err)
	}
}

func TestCompileAllowsWindowsInitialStateAssertionWithoutActions(t *testing.T) {
	r, a, i := interactionInput()
	a.ObservationPlans[0].Target = TargetWindows
	a.InteractionCases[0].Actions = nil
	a.InteractionCases[0].Assertions = []InteractionAssertion{{
		ID:       "initial-count",
		Kind:     AssertionEquals,
		Selector: InteractionSelector{AutomationID: "CounterDisplay"},
		Property: "text",
		Expected: "Count: 0",
	}}
	if _, err := Compile(r, a, i); err != nil {
		t.Fatalf("Windows launch-state assertion was rejected: %v", err)
	}
}

func TestCompileRejectsValueBearingExistenceAssertion(t *testing.T) {
	r, a, i := interactionInput()
	a.InteractionCases[0].Assertions = []InteractionAssertion{{
		ID:       "not-wrong-text",
		Kind:     AssertionNotExists,
		Selector: InteractionSelector{Role: "alert"},
		Property: "text",
		Expected: "Access denied",
	}}
	_, err := Compile(r, a, i)
	if err == nil || !strings.Contains(err.Error(), "presence-only") {
		t.Fatalf("value-bearing not_exists assertion was accepted: %v", err)
	}
}

func TestCompileRejectsContradictoryAssertionsForSameSelector(t *testing.T) {
	r, a, i := interactionInput()
	a.InteractionCases[0].Assertions = []InteractionAssertion{
		{ID: "welcome", Kind: AssertionEquals, Selector: InteractionSelector{Role: "alert"}, Property: "text", Expected: "Welcome"},
		{ID: "missing-alert", Kind: AssertionNotExists, Selector: InteractionSelector{Role: "alert"}},
	}
	_, err := Compile(r, a, i)
	if err == nil || !strings.Contains(err.Error(), "contradictory") {
		t.Fatalf("contradictory assertions for one selector were accepted: %v", err)
	}
}

func TestCompileRejectsUnsafeInteractionSemantics(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*AcceptanceRevision)
	}{
		{
			name: "external navigation",
			mutate: func(a *AcceptanceRevision) {
				a.InteractionCases[0].Actions[0].Path = "https://example.com/login"
			},
		},
		{
			name: "arbitrary script action",
			mutate: func(a *AcceptanceRevision) {
				a.InteractionCases[0].Actions[0] = InteractionAction{ID: "script", Kind: "javascript", Value: "fetch('/secret')"}
			},
		},
		{
			name: "untrusted start command",
			mutate: func(a *AcceptanceRevision) {
				a.ObservationPlans[0].StartCommandID = ""
			},
		},
		{
			name: "windows assertion without accessible selector",
			mutate: func(a *AcceptanceRevision) {
				a.ObservationPlans[0].Target = TargetWindows
				a.InteractionCases[0].Actions = []InteractionAction{{ID: "click", Kind: ActionClick, Selector: InteractionSelector{TestID: "canvas-point"}}}
				a.InteractionCases[0].Assertions = []InteractionAssertion{{ID: "pixel", Kind: AssertionExists, Selector: InteractionSelector{TestID: "canvas-point"}}}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r, a, i := interactionInput()
			test.mutate(&a)
			if _, err := Compile(r, a, i); err == nil {
				t.Fatal("unsafe interaction was accepted")
			}
		})
	}
}
