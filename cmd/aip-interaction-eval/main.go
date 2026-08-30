// aip-interaction-eval is a development-only HCI10 evaluator. It is separate
// from the user-facing aip command on purpose: preflight is safe by default,
// and live provider calls require an explicit mode flag.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"reasonix/internal/aip/interactioneval"
)

func main() {
	mode := flag.String("mode", string(interactioneval.RunModePreflight), "preflight or live")
	suite := flag.String("suite", string(interactioneval.SuiteHCI10), "hci10 or professional")
	subject := flag.String("subject", string(interactioneval.SubjectAIP), "aip or reasonix")
	output := flag.String("output", `D:\AI编程项目\AIP-experiments\interaction-hci10-20260826`, "empty output directory for this suite")
	runtimeRevision := flag.String("runtime-revision", "", "immutable revision of the evaluated runtime")
	evaluatorRevision := flag.String("evaluator-revision", "", "revision of this evaluator")
	model := flag.String("model", "deepseek-v4-flash", "configured model for live trials")
	providerHome := flag.String("provider-home", "", "source Reasonix/AIP config directory; omitted uses the current configured home")
	scenarios := flag.String("scenario", "", "comma-separated scenario IDs")
	variants := flag.String("variant", "", "comma-separated variant IDs")
	repeat := flag.Int("repeat", 1, "repeat each selected variant (1-5)")
	maxCalls := flag.Int("max-calls", 24, "maximum model calls per trial (at most 24)")
	budgetCap := flag.Float64("budget-cap-cny", 0, "optional lower cap for every trial; cannot raise scenario caps")
	globalBudget := flag.Float64("global-budget-cny", 10, "professional suite hard cap; cannot exceed CNY 10")
	batchBudget := flag.Float64("batch-budget-cny", 0, "hard cap for this invocation; defaults to the global cap")
	costLedger := flag.String("cost-ledger", "", "shared professional cost ledger path")
	usdToCNY := flag.Float64("usd-to-cny", 0, "explicit USD-to-CNY rate for mixed-currency provider receipts")
	reasonixBinary := flag.String("reasonix-binary", "", "isolated unmodified Reasonix binary for baseline trials")
	timeout := flag.Duration("timeout", 0, "optional lower per-trial timeout")
	flag.Parse()

	currencyRates := map[string]float64{}
	if *usdToCNY > 0 {
		currencyRates["USD"] = *usdToCNY
	}
	comparison, err := interactioneval.RunSuite(context.Background(), interactioneval.RunOptions{
		Mode:               interactioneval.RunMode(strings.TrimSpace(*mode)),
		Suite:              interactioneval.SuiteKind(strings.TrimSpace(*suite)),
		Subject:            interactioneval.EvaluationSubject(strings.TrimSpace(*subject)),
		OutputRoot:         strings.TrimSpace(*output),
		SourceRevision:     sourceRevision(),
		RuntimeRevision:    strings.TrimSpace(*runtimeRevision),
		EvaluatorRevision:  strings.TrimSpace(*evaluatorRevision),
		Model:              strings.TrimSpace(*model),
		ProviderHome:       strings.TrimSpace(*providerHome),
		ScenarioIDs:        scenarioIDs(*scenarios),
		VariantIDs:         commaValues(*variants),
		Repeat:             *repeat,
		MaxModelCalls:      *maxCalls,
		MaxTrialBudgetCNY:  *budgetCap,
		GlobalBudgetCNY:    *globalBudget,
		BatchBudgetCNY:     *batchBudget,
		CostLedgerPath:     strings.TrimSpace(*costLedger),
		CurrencyRatesToCNY: currencyRates,
		ReasonixBinary:     strings.TrimSpace(*reasonixBinary),
		Timeout:            *timeout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "aip-interaction-eval:", err)
		os.Exit(1)
	}
	if interactioneval.RunMode(strings.TrimSpace(*mode)) == interactioneval.RunModePreflight {
		fmt.Printf("AIP %s preflight prepared %d isolated trials at %s. No Controller, model, or provider was started.\n", strings.TrimSpace(*suite), len(comparison.Trials), strings.TrimSpace(*output))
		return
	}
	fmt.Printf("AIP %s live suite recorded %d trials: runtime %d passed, %d failed; model tasks %d Harness-verified, %d unverified, %d environment-blocked. Artifacts: %s\n", strings.TrimSpace(*suite), len(comparison.Trials), comparison.Passed, comparison.Failed, comparison.ModelVerified, comparison.ModelUnverified, comparison.EnvironmentBlocked, strings.TrimSpace(*output))
}

func scenarioIDs(value string) []interactioneval.ScenarioID {
	values := commaValues(value)
	result := make([]interactioneval.ScenarioID, 0, len(values))
	for _, item := range values {
		result = append(result, interactioneval.ScenarioID(item))
	}
	return result
}

func commaValues(value string) []string {
	var result []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}

func sourceRevision() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(output))
}
