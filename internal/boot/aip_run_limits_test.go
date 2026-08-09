package boot

import (
	"runtime"
	"testing"

	"reasonix/internal/control"
)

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

func TestNativeAIPWindowsIsolatedFallbackIsExplicit(t *testing.T) {
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "")
	if nativeAIPWindowsIsolatedFallback() {
		t.Fatal("fallback enabled without explicit host setting")
	}
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "true")
	if runtime.GOOS == "windows" && !nativeAIPWindowsIsolatedFallback() {
		t.Fatal("fallback did not enable on Windows")
	}
	if runtime.GOOS != "windows" && nativeAIPWindowsIsolatedFallback() {
		t.Fatal("fallback enabled outside Windows")
	}
}

func TestNativeAIPUserRoleIsDisabledByDefault(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "")
	if got := nativeAIPUserRole(""); got != "" {
		t.Fatalf("role = %q, want ordinary user session", got)
	}
}

func TestNativeAIPUserRoleAllowsExplicitHostOptIn(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "true")
	if got := nativeAIPUserRole(""); got != control.AIPRoleUser {
		t.Fatalf("role = %q, want %q", got, control.AIPRoleUser)
	}
}

func TestNativeAIPUserRolePreservesInternalRole(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "true")
	if got := nativeAIPUserRole(control.AIPRoleBuilder); got != control.AIPRoleBuilder {
		t.Fatalf("role = %q, want explicit internal role %q", got, control.AIPRoleBuilder)
	}
}

func TestNativeAIPPricingCurrencyUsesCNYOnlyForNativeUserRole(t *testing.T) {
	if got := nativeAIPPricingCurrency(true, "USD"); got != "CNY" {
		t.Fatalf("native AIP pricing currency = %q, want CNY", got)
	}
	if got := nativeAIPPricingCurrency(false, "USD"); got != "USD" {
		t.Fatalf("ordinary CLI pricing currency = %q, want USD", got)
	}
}
