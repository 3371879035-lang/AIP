package boot

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"reasonix/internal/aip/contract"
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

func TestNativeAIPRunLimitsUseBoundedExplicitFrontendOptions(t *testing.T) {
	t.Setenv("AIP_RUN_BUDGET_CNY", "1")
	t.Setenv("AIP_RUN_MAX_MODEL_CALLS", "8")
	budget, maxCalls := nativeAIPRunLimitsFor(&NativeAIPRunOptions{
		Budget: contract.Money{Amount: 2, Currency: "CNY"}, MaxModelCalls: 24,
	})
	if budget.Amount != 2 || budget.Currency != "CNY" || maxCalls != 24 {
		t.Fatalf("explicit options = budget=%+v maxCalls=%d", budget, maxCalls)
	}

	budget, maxCalls = nativeAIPRunLimitsFor(&NativeAIPRunOptions{
		Budget: contract.Money{Amount: 21, Currency: "CNY"}, MaxModelCalls: 49,
	})
	if budget.Amount != 1 || maxCalls != 8 {
		t.Fatalf("unsafe explicit options bypassed host bounds: budget=%+v maxCalls=%d", budget, maxCalls)
	}
}

func TestNativeAIPWindowsIsolatedFallbackDefaultsOnForWindows(t *testing.T) {
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "")
	if runtime.GOOS == "windows" && !nativeAIPWindowsIsolatedFallback() {
		t.Fatal("isolated fallback was not enabled for the native Windows runtime")
	}
	if runtime.GOOS != "windows" && nativeAIPWindowsIsolatedFallback() {
		t.Fatal("fallback enabled outside Windows")
	}
	t.Setenv("AIP_WINDOWS_ISOLATED_FALLBACK", "false")
	if nativeAIPWindowsIsolatedFallback() {
		t.Fatal("explicit host opt-out did not disable fallback")
	}
}

func TestNativeAIPUserRoleIsEnabledByDefault(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "")
	if !nativeAIPUserRoleEnabled("") {
		t.Fatal("native AIP was not enabled for the ordinary user session")
	}
	if got := nativeAIPUserRole(""); got != control.AIPRoleUser {
		t.Fatalf("role = %q, want native AIP user", got)
	}
}

func TestNativeAIPUserRoleAllowsExplicitHostOptOut(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "false")
	if nativeAIPUserRoleEnabled("") {
		t.Fatal("explicit host opt-out did not disable native AIP")
	}
	if shouldAttachNativeAIP(false, control.AIPRoleUser) {
		t.Fatal("disabled native AIP still attached a coordinator")
	}
}

func TestNativeAIPUserRolePreservesInternalRole(t *testing.T) {
	t.Setenv("AIP_NATIVE_USER_ROLE", "true")
	if got := nativeAIPUserRole(control.AIPRoleBuilder); got != control.AIPRoleBuilder {
		t.Fatalf("role = %q, want explicit internal role %q", got, control.AIPRoleBuilder)
	}
}

func TestShouldAttachNativeAIPRejectsInternalRoles(t *testing.T) {
	if !shouldAttachNativeAIP(true, control.AIPRoleUser) {
		t.Fatal("enabled user role did not attach native AIP")
	}
	if shouldAttachNativeAIP(true, control.AIPRoleBuilder) {
		t.Fatal("internal Builder role recursively attached native AIP")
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

func TestBoundedNativeAIPTaskRootKeepsNestedLaunchDirectory(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "packages", "target")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := boundedNativeAIPTaskRoot(root, nested); got != nested {
		t.Fatalf("task root = %q, want nested launch directory %q", got, nested)
	}
	outside := t.TempDir()
	if got := boundedNativeAIPTaskRoot(root, outside); got != root {
		t.Fatalf("outside launch directory escaped project boundary: %q", got)
	}
}
