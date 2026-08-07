package boot

import "testing"

func TestNativeAIPRunLimitsDefaults(t *testing.T) {
	t.Setenv("AIP_RUN_BUDGET_CNY", "")
	t.Setenv("AIP_RUN_MAX_MODEL_CALLS", "")

	budget, maxCalls := nativeAIPRunLimits()
	if budget.Amount != defaultNativeAIPBudgetCNY || budget.Currency != "CNY" {
		t.Fatalf("budget = %+v, want default CNY budget", budget)
	}
	if maxCalls != defaultNativeAIPMaxModelCalls {
		t.Fatalf("max calls = %d, want %d", maxCalls, defaultNativeAIPMaxModelCalls)
	}
}

func TestNativeAIPRunLimitsAcceptsBoundedHostOverrides(t *testing.T) {
	t.Setenv("AIP_RUN_BUDGET_CNY", "4.5")
	t.Setenv("AIP_RUN_MAX_MODEL_CALLS", "24")

	budget, maxCalls := nativeAIPRunLimits()
	if budget.Amount != 4.5 || budget.Currency != "CNY" {
		t.Fatalf("budget = %+v, want host override", budget)
	}
	if maxCalls != 24 {
		t.Fatalf("max calls = %d, want 24", maxCalls)
	}
}

func TestNativeAIPRunLimitsRejectsUnsafeOverrides(t *testing.T) {
	t.Setenv("AIP_RUN_BUDGET_CNY", "20.01")
	t.Setenv("AIP_RUN_MAX_MODEL_CALLS", "49")

	budget, maxCalls := nativeAIPRunLimits()
	if budget.Amount != defaultNativeAIPBudgetCNY {
		t.Fatalf("budget = %v, want default", budget.Amount)
	}
	if maxCalls != defaultNativeAIPMaxModelCalls {
		t.Fatalf("max calls = %d, want default", maxCalls)
	}
}
