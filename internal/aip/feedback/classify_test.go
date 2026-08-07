package feedback

import (
	"slices"
	"testing"
)

func TestClassifyReplyRecognizesExplicitFeedbackWithoutTreatingChatAsFeedback(t *testing.T) {
	tests := []struct {
		input   string
		outcome UserOutcome
		routes  []RoutingKind
		matched bool
	}{
		{"这次结果不满意，需要调整并且以后解释简洁一些", OutcomeUnsatisfied, []RoutingKind{RouteCurrentTask, RoutePreference}, true},
		{"以后都这样写，保留这个风格", OutcomeUnknown, []RoutingKind{RoutePreference}, true},
		{"这次结果符合要求，很满意", OutcomeSatisfied, nil, true},
		{"直接跳过反馈", OutcomeSkipped, nil, true},
		{"为什么这里使用 mutex？", OutcomeUnknown, nil, false},
	}
	for _, test := range tests {
		outcome, routes, matched := ClassifyReply(test.input)
		if outcome != test.outcome || !slices.Equal(routes, test.routes) || matched != test.matched {
			t.Fatalf("ClassifyReply(%q) = (%q, %#v, %v), want (%q, %#v, %v)", test.input, outcome, routes, matched, test.outcome, test.routes, test.matched)
		}
	}
}

func TestExplicitPreferencePreservesOnlyFutureWorkInstruction(t *testing.T) {
	statement, scope, global, ok := ExplicitPreference("这次结果不满意；以后都用简洁的交付说明")
	if !ok || statement != "以后都用简洁的交付说明" || scope != ScopeGlobal || !global {
		t.Fatalf("explicit preference = (%q, %q, %v, %v)", statement, scope, global, ok)
	}
	if _, _, _, ok := ExplicitPreference("这次需要调整登录按钮"); ok {
		t.Fatal("current-task correction became a preference")
	}
}

func TestExplicitPreferenceUseOutcomeRequiresAUserReference(t *testing.T) {
	candidate := PreferenceCandidate{ID: "concise", EpisodeIDs: []string{"episode"}, Statement: "交付说明保持简洁", Scope: ScopeProject}
	if outcome, _, matched := ExplicitPreferenceUseOutcome(candidate, "代码功能符合要求，我很满意", OutcomeSatisfied); matched || outcome != "" {
		t.Fatalf("general satisfaction attributed a preference: %q %v", outcome, matched)
	}
	if outcome, _, matched := ExplicitPreferenceUseOutcome(candidate, "交付说明很简洁，请保留这种做法", OutcomeSatisfied); !matched || outcome != UseHelped {
		t.Fatalf("explicit retained preference = %q %v", outcome, matched)
	}
	if outcome, _, matched := ExplicitPreferenceUseOutcome(candidate, "交付说明不要这么简洁，改详细一些", OutcomePartial); !matched || outcome != UseRejected {
		t.Fatalf("explicit rejected preference = %q %v", outcome, matched)
	}
}
