package adapter

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"reasonix/internal/aip/checker"
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	"reasonix/internal/aip/reflection"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/semantic"
)

func TestParseIdeaBriefAcceptsFencedJSONButRequiresIntent(t *testing.T) {
	brief, err := parseIdeaBrief("```json\n{\"intent_summary\":\"Fix parser\",\"requirements\":[\"suffixes work\"],\"non_goals\":[],\"unknowns\":[],\"evidence_refs\":[]}\n```", "raw")
	if err != nil {
		t.Fatal(err)
	}
	if brief.IntentSummary != "Fix parser" || brief.RawRequest != "raw" {
		t.Fatalf("brief = %+v", brief)
	}
	if _, err := parseIdeaBrief(`{"intent_summary":"","requirements":[],"non_goals":[],"unknowns":[],"evidence_refs":[]}`, "raw"); err == nil {
		t.Fatal("empty intent was accepted")
	}
}

func TestParseIdeaBriefPreservesReadOnlyDispositionAndEvidenceFacts(t *testing.T) {
	brief, err := parseIdeaBrief(`{
		"intent_summary":"diagnose the slow response",
		"state_change_required":false,
		"requirements":["explain the cause from current evidence"],
		"non_goals":["do not modify the project"],
		"facts":[{"id":"fact-1","statement":"the fixture returns a constant delay","evidence":"api.py"}],
		"unknowns":[],
		"evidence_refs":["source:user-request","api.py"]
	}`, "raw")
	if err != nil {
		t.Fatal(err)
	}
	if brief.StateChangeRequired == nil || *brief.StateChangeRequired {
		t.Fatalf("read-only semantic disposition was lost: %+v", brief)
	}
	if len(brief.Facts) != 1 || brief.Facts[0].Evidence != "api.py" {
		t.Fatalf("evidence-backed facts were lost: %+v", brief.Facts)
	}
}

func TestIdeaBriefEvidenceCannotExpandBeyondProvidedProjectContext(t *testing.T) {
	brief := contract.IdeaBrief{EvidenceRefs: []string{"source:user-request", "approved.py"}}
	if err := validateIdeaBriefEvidence(brief, []string{"approved.py", "test_approved.py"}); err != nil {
		t.Fatal(err)
	}
	brief.EvidenceRefs = append(brief.EvidenceRefs, "unseen-secret.py")
	if err := validateIdeaBriefEvidence(brief, []string{"approved.py", "test_approved.py"}); err == nil {
		t.Fatal("aligner expanded evidence beyond its supplied read context")
	}
	brief.EvidenceRefs = []string{"source:invented-authority"}
	if err := validateIdeaBriefEvidence(brief, []string{"approved.py"}); err == nil {
		t.Fatal("aligner invented a non-user logical evidence source")
	}
}

func TestIdeaBriefEvidenceAcceptsLocationsWithinApprovedPathOnly(t *testing.T) {
	brief := contract.IdeaBrief{EvidenceRefs: []string{
		"approved.py:L10-L20",
		"approved.py passim",
		"test_approved.py#L8",
	}}
	if err := validateIdeaBriefEvidence(brief, []string{"approved.py", "test_approved.py"}); err != nil {
		t.Fatalf("approved location annotations were rejected: %v", err)
	}

	brief.EvidenceRefs = []string{"approved.py.secret:L1"}
	if err := validateIdeaBriefEvidence(brief, []string{"approved.py"}); err == nil {
		t.Fatal("path-prefix impersonation was accepted as approved evidence")
	}
}

func TestIdeaBriefEvidenceCanonicalizesSourcePrefixedApprovedPaths(t *testing.T) {
	brief, err := normalizeIdeaBriefEvidence(contract.IdeaBrief{EvidenceRefs: []string{
		"source:user-request",
		"source:README.md",
		"source:README.md:L10-L20",
	}}, []string{"README.md"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "README.md:L10-L20", "source:user-request"}
	if !slices.Equal(brief.EvidenceRefs, want) {
		t.Fatalf("canonical evidence refs = %#v, want %#v", brief.EvidenceRefs, want)
	}
	if _, err := normalizeIdeaBriefEvidence(contract.IdeaBrief{EvidenceRefs: []string{"source:forbidden.md"}}, []string{"README.md"}); err == nil {
		t.Fatal("source prefix expanded evidence authority")
	}
}

func TestIdeaBriefEvidenceCanonicalizesFullWidthDescriptionsWithoutExpandingAuthority(t *testing.T) {
	brief, err := normalizeIdeaBriefEvidence(contract.IdeaBrief{EvidenceRefs: []string{
		"source:user-request（任务目标与保护边界）",
		"README.md（官方 1v1 接口说明）",
		"source:hok_env/pyproject.toml（Python 与依赖约束）",
	}}, []string{"README.md", "hok_env/pyproject.toml"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "hok_env/pyproject.toml", "source:user-request"}
	if !slices.Equal(brief.EvidenceRefs, want) {
		t.Fatalf("canonical evidence refs = %#v, want %#v", brief.EvidenceRefs, want)
	}

	_, err = normalizeIdeaBriefEvidence(contract.IdeaBrief{EvidenceRefs: []string{
		"README.md.secret（not an approved path）",
	}}, []string{"README.md"})
	if err == nil {
		t.Fatal("full-width annotation expanded evidence authority")
	}
}

func TestParseSpecCheckBindsRuntimeIdentityAndRejectsInventedRefs(t *testing.T) {
	frame := semantic.NormalizeMeaningFrame(semantic.MeaningFrame{
		ID: "meaning-1", RawRequest: "fix parser", Goal: "fix parser",
		Requirements: []semantic.MeaningRequirement{{
			ID: "req-1", Semantics: contract.RequirementSemantics{ObservableResult: "parser returns the expected value"},
			SourceRefs: []string{"source:user-request"},
		}},
	})
	result, err := parseSpecCheckResult(`{"verdict":"pass","findings":[],"evidence_refs":["source:user-request"]}`, frame, "spec-session")
	if err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "spec-session" || result.CallID == "" || result.MeaningFrameSHA256 == "" {
		t.Fatalf("spec check identity = %#v", result)
	}
	_, err = parseSpecCheckResult(`{"verdict":"needs_input","findings":[{"id":"f","kind":"invention","summary":"invented","claim_ref":"missing","source_ref":"source:user-request"}]}`, frame, "spec-session")
	if err == nil {
		t.Fatal("spec checker invented an unknown claim reference")
	}
}

func TestSpecCheckerPromptCannotRewriteAuthority(t *testing.T) {
	frame := semantic.MeaningFrame{ID: "meaning-1", RawRequest: "fix parser", Goal: "fix parser"}
	prompt, err := specCheckerPrompt(frame)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"read-only", "cannot rewrite", "cannot", "Return JSON only"} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("spec checker prompt missing %q", required)
		}
	}
}

func TestSemanticRepairPromptTreatsFindingsAsTransferDefectsNotNewAuthority(t *testing.T) {
	frame := semantic.NormalizeMeaningFrame(semantic.MeaningFrame{
		ID: "meaning-1", RawRequest: "Build real training and preserve the read-only platform.", Goal: "bounded bootstrap experiment",
		Requirements: []semantic.MeaningRequirement{{ID: "req-001", Description: "bounded bootstrap experiment", SourceRefs: []string{"source:user-request"}}},
	})
	hash, err := semantic.MeaningFrameSHA256(frame)
	if err != nil {
		t.Fatal(err)
	}
	check := semantic.SpecCheckResult{
		Version: semantic.SpecCheckVersion, MeaningFrameSHA256: hash, Verdict: semantic.SpecCheckNeedsInput,
		Findings: []semantic.SpecFinding{{ID: "f1", Kind: "omission", Summary: "real training omitted", ClaimRef: "goal", SourceRef: "source:user-request"}},
	}
	prompt, err := semanticRepairPrompt(frame.RawRequest, []string{"README.md"}, frame, check)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"new read-only semantic-repair session",
		"This is not a request for a new user value decision",
		"directly supported by the user request",
		"Do not choose frameworks, algorithms, file scope, acceptance criteria, or implementation details",
		"real training omitted",
		"README.md",
	} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("semantic repair prompt missing %q: %s", required, prompt)
		}
	}
}

func TestParseIdeaBriefAcceptsMeaningRequirementObjectsWithoutTrustingExtraFields(t *testing.T) {
	brief, err := parseIdeaBrief(`{
		"intent_summary":"run real training",
		"requirements":[
			{"id":"invented-id","description":"consume real platform data","source_refs":["invented-source"]},
			{"description":"save an optimizer checkpoint"}
		],
		"non_goals":[],"unknowns":[],"evidence_refs":["README.md"]
	}`, "authoritative raw request")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(brief.Requirements, []string{"consume real platform data", "save an optimizer checkpoint"}) {
		t.Fatalf("structured requirements = %#v", brief.Requirements)
	}
	if brief.RawRequest != "authoritative raw request" || !slices.Equal(brief.EvidenceRefs, []string{"README.md"}) {
		t.Fatalf("idea brief authority changed: %#v", brief)
	}
	if _, err := parseIdeaBrief(`{"intent_summary":"bad","requirements":[{"id":"no-description"}]}`, "raw"); err == nil {
		t.Fatal("structured requirement without description was accepted")
	}
}

func TestGroupedIdeaBriefRequiresOneFormatRepairWithoutCollapsingTheRequest(t *testing.T) {
	grouped := `{
		"intent_summary":"build a bounded training experiment",
		"requirements":{
			"immutable boundaries":["create only the new experiment directory","leave the platform and license read-only"],
			"training evidence":["send real platform observations through forward","save and reload a checkpoint"]
		},
		"non_goals":[],"unknowns":[],
		"evidence_refs":[{"path":"README.md","role":"platform-documentation"}]
	}`
	if _, err := parseIdeaBrief(grouped, "authoritative request"); !errors.Is(err, ErrIdeaBriefFormat) {
		t.Fatalf("grouped requirements error = %v, want bounded format error", err)
	}
	prompt, err := alignmentFormatRepairPrompt("authoritative request", []string{"README.md"}, grouped, "requirements must be an array")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"new independent session", "Flatten any grouped requirements", "exact schema", "README.md"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("format repair prompt missing %q: %s", want, prompt)
		}
	}
	repaired := `{
		"intent_summary":"build a bounded training experiment",
		"requirements":["create only the new experiment directory","leave the platform and license read-only","send real platform observations through forward","save and reload a checkpoint"],
		"non_goals":[],"unknowns":[],"evidence_refs":["README.md"]
	}`
	brief, err := parseIdeaBrief(repaired, "authoritative request")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(brief.Requirements, []string{
		"create only the new experiment directory",
		"leave the platform and license read-only",
		"save and reload a checkpoint",
		"send real platform observations through forward",
	}) {
		t.Fatalf("repair lost grouped requirements: %#v", brief.Requirements)
	}
	if len(brief.Requirements) == 1 && brief.Requirements[0] == "authoritative request" {
		t.Fatalf("repair collapsed the request into fallback text: %#v", brief.Requirements)
	}
}

func TestDecodeModelJSONPrefersFinalJSONFenceAfterProseBraces(t *testing.T) {
	var value struct {
		Cases []contract.BehaviorCase `json:"cases"`
	}
	text := "Analysis mentions {not JSON} first.\n```json\n{\"cases\":[{\"id\":\"gap\",\"requirement_ids\":[\"req-1\"],\"kind\":\"boundary\",\"given\":\"x\",\"when\":\"run\",\"then\":\"y\"}]}\n```"
	if err := decodeModelJSON(text, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Cases) != 1 || value.Cases[0].ID != "gap" {
		t.Fatalf("decoded value = %#v", value)
	}
}

func TestDecodeModelJSONFindsUnfencedFinalObjectAfterProseBraces(t *testing.T) {
	var value struct {
		Cases []contract.BehaviorCase `json:"cases"`
	}
	text := "The public samples cover counts {0, 1, 3}.\n" +
		`{"cases":[{"id":"gap","requirement_ids":["req-1"],"kind":"boundary","given":"x","when":"run","then":"y"}]}`
	if err := decodeModelJSON(text, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Cases) != 1 || value.Cases[0].ID != "gap" {
		t.Fatalf("decoded value = %#v", value)
	}
}

func TestBudgetMeterUsesNativeCurrencyAndSharedCallLimit(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 2)
	if err := meter.BeginCall(); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddMoney(contract.Money{Amount: 0.03, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	if err := meter.BeginCall(); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddMoney(contract.Money{Amount: 0.02, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	if err := meter.BeginCall(); err == nil {
		t.Fatal("third model call exceeded the shared call limit")
	}
	status := meter.Status()
	if status.Calls != 2 || status.Spent.Amount != 0.05 || status.Spent.Currency != "CNY" || status.StopReason != "model-call-limit" {
		t.Fatalf("budget status = %+v", status)
	}
}

func TestBudgetMeterAssignsParallelCallCostsBySession(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 1, Currency: "CNY"}, 2)
	if err := meter.BeginRoleCall("research-a", "session-a"); err != nil {
		t.Fatal(err)
	}
	if err := meter.BeginRoleCall("research-b", "session-b"); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddCallMoney("session-a", contract.Money{Amount: 0.03, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddCallMoney("session-b", contract.Money{Amount: 0.07, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}

	calls := meter.CallManifest().Calls
	if len(calls) != 2 || calls[0].Cost.Amount != 0.03 || calls[1].Cost.Amount != 0.07 {
		t.Fatalf("parallel call costs were not bound to their sessions: %#v", calls)
	}
}

func TestL1ArbitrationPromptSeparatesCriticFromEvidenceIDs(t *testing.T) {
	prompt, err := l1ArbitrationPrompt(graph.L3OutcomePublication{EvidenceIDs: []string{"harness", "checker"}}, graph.L2CriticRecord{EvidenceIDs: []string{"harness"}}, "context")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"l2_critic section is advisory analysis, not an Evidence ID", `"allowed_evidence_ids":["checker","harness"]`, "exact values in allowed_evidence_ids", "inspect_runtime", "stop stops the entire task", "choose continue_checker if no concrete blocker remains"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("L1 arbitration prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestParseL1ArbitrationRecordRejectsVerifiedStopContradiction(t *testing.T) {
	publication := graph.L3OutcomePublication{StopReason: "harness-verified", TechnicalPass: true, ScopeValid: true, EvidenceIDs: []string{"harness"}}
	critic := graph.L2CriticRecord{Recommendation: "continue_checker", EvidenceIDs: []string{"harness"}}
	if _, err := parseL1ArbitrationRecord(`{"decision":"stop","reason":"task is complete; no action required","evidence_ids":["harness"]}`, publication, critic); err == nil {
		t.Fatal("L1 parser accepted the run-017 verified-stop contradiction")
	}
	if _, err := parseL1ArbitrationRecord(`{"decision":"continue_checker","reason":"verified work needs independent postcheck","evidence_ids":["harness"]}`, publication, critic); err != nil {
		t.Fatalf("L1 parser rejected the evidence-consistent continuation: %v", err)
	}
}

func TestParseL2ReplanRecordKeepsRecoveryBoundedToPublishedEvidence(t *testing.T) {
	publication := graph.L3OutcomePublication{EvidenceIDs: []string{"harness"}}
	critic := graph.L2CriticRecord{Recommendation: "replan_l2", EvidenceIDs: []string{"harness"}}
	arbitration := graph.L1ArbitrationRecord{Decision: "replan_l2", Reason: "replan", EvidenceIDs: []string{"harness"}}
	record, err := parseL2ReplanRecord(`{"action":"stop","reason":"frozen acceptance needs a new revision","l3_advisory_context":"","evidence_ids":["harness"]}`, publication, critic, arbitration)
	if err != nil || record.Action != "stop" || record.PublicationHash == "" || record.CriticHash == "" || record.ArbitrationHash == "" {
		t.Fatalf("record=%#v err=%v", record, err)
	}
	if _, err := parseL2ReplanRecord(`{"action":"retry_l3","reason":"try","l3_advisory_context":"edit hidden tests","evidence_ids":["hidden-test"]}`, publication, critic, arbitration); err == nil {
		t.Fatal("L2 replan accepted unavailable evidence")
	}
}

func TestOutcomeCriticPromptAndParserBindEvidenceAuthority(t *testing.T) {
	publication := graph.L3OutcomePublication{
		Attempt: 2, Goal: "repair the public behavior", Requirements: []string{"tests pass"},
		CanonicalDiff: "diff --git a/app.go b/app.go", PriorCanonicalDiffs: []string{"diff --git a/app.go b/app.go\n-old\n+first"},
		PatchMetrics:       graph.PatchMetrics{AddedLines: 1, DeletedLines: 1, ChangedFiles: 1, SameFailureCount: 2},
		FailureFingerprint: "same-public-failure", EvidenceIDs: []string{"harness"},
	}
	prompt, err := outcomeCriticPrompt(publication, `{"evidence_ids":["bootstrap-unittest"]}`, "unavailable evidence")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"allowed_evidence_ids":["harness"]`, `"patch_metrics"`, `"prior_canonical_diffs"`, `"goal":"repair the public behavior"`, "copy only exact values", "invalid_output", "Contract repair"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("outcome critic repair prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"L2 method context", "shared role memory", "context_view"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("fact-only diagnosis prompt leaked %q:\n%s", forbidden, prompt)
		}
	}
	if _, err := parseOutcomeCriticCandidate(`{"findings":["failure"],"alternatives":[],"recommendation":"retry_l3","failure_evidence_assessment":{"failure_class":"implementation","repair_scope":"local","evidence_sufficient":true,"recommended_action":"retry_l3","code_change_required":true,"evidence_ids":["bootstrap-unittest"]},"evidence_ids":["bootstrap-unittest"]}`, publication); err == nil {
		t.Fatal("outcome critic accepted an unavailable evidence id")
	}
	candidate, err := parseOutcomeCriticCandidate(`{"findings":["failure"],"alternatives":[],"recommendation":"retry_l3","failure_evidence_assessment":{"failure_class":"implementation","repair_scope":"local","evidence_sufficient":true,"recommended_action":"retry_l3","code_change_required":true,"evidence_ids":["harness"]},"evidence_ids":["harness"]}`, publication)
	if err != nil || candidate.Recommendation != "retry_l3" || !candidate.Assessment.CodeChangeRequired || candidate.Assessment.RepairScope != graph.RepairLocal {
		t.Fatalf("valid outcome critic candidate=%#v err=%v", candidate, err)
	}
	if _, err := parseOutcomeCriticCandidate(`{"findings":["failure"],"alternatives":[],"recommendation":"retry_l3","failure_evidence_assessment":{"failure_class":"unknown","repair_scope":"unknown","evidence_sufficient":false,"recommended_action":"inspect_runtime","code_change_required":false,"evidence_ids":["harness"]},"evidence_ids":["harness"]}`, publication); err == nil {
		t.Fatal("outcome critic accepted a recommendation that disagrees with its assessment")
	}
}

func TestOutcomeCriticContractFallbackPreservesHostEvidence(t *testing.T) {
	failed := graph.L3OutcomePublication{StopReason: "builder-worker-error", EvidenceIDs: []string{"harness"}}
	record := fallbackOutcomeCriticRecord(failed, errors.New("invalid JSON"))
	if record.Recommendation != "inspect_runtime" || record.PublicationHash != graph.HashJSONOrEmpty(failed) || record.Assessment == nil || record.Assessment.EvidenceSufficient {
		t.Fatalf("failed fallback = %+v", record)
	}
	if len(record.EvidenceIDs) != 1 || record.EvidenceIDs[0] != "harness" {
		t.Fatalf("fallback changed evidence authority: %+v", record.EvidenceIDs)
	}
	verified := graph.L3OutcomePublication{StopReason: "harness-verified", TechnicalPass: true, ScopeValid: true, EvidenceIDs: []string{"harness"}}
	if got := fallbackOutcomeCriticRecord(verified, errors.New("invalid JSON")).Recommendation; got != "continue_checker" {
		t.Fatalf("verified fallback recommendation = %q", got)
	}
}

func TestBudgetMeterProducesHonestRoleCallManifest(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 3)
	if err := meter.SetModelIdentity("deepseek", "deepseek-v4-flash", "https://api.deepseek.com/"); err != nil {
		t.Fatal(err)
	}
	if err := meter.BeginRoleCall("verifier", "session-verifier"); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddMoney(contract.Money{Amount: 0.01, Currency: "￥"}); err != nil {
		t.Fatal(err)
	}
	meter.CompleteCall("session-verifier", "{中文验收}")
	manifest := meter.CallManifest()
	if !manifest.Honest || !manifest.HasRealCalls || manifest.Budget.Calls != 1 || len(manifest.Calls) != 1 {
		t.Fatalf("call manifest = %+v", manifest)
	}
	record := manifest.Calls[0]
	if record.Role != "verifier" || record.SessionID != "session-verifier" || !record.OutputRecorded || record.TranscriptSHA256 == "" || record.Cost.Currency != "CNY" {
		t.Fatalf("call record = %+v", record)
	}
	if !manifest.SameIdentity || manifest.Identity.Model != "deepseek-v4-flash" || record.Identity.IdentitySHA256 != manifest.Identity.IdentitySHA256 || manifest.Identity.EndpointSHA256 == "" {
		t.Fatalf("model identity was not bound to the role call: %+v", manifest)
	}
	if err := meter.SetModelIdentity("deepseek", "different-model", "https://api.deepseek.com"); err == nil {
		t.Fatal("model identity changed after role calls began")
	}
	zero := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 3).CallManifest()
	if !zero.Honest || zero.HasRealCalls || zero.Budget.Calls != 0 {
		t.Fatalf("zero-call manifest pretended to be an experiment: %+v", zero)
	}
	synthetic := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 3)
	synthetic.MarkSynthetic("scripted-provider")
	if err := synthetic.BeginRoleCall("builder", "synthetic-session"); err != nil {
		t.Fatal(err)
	}
	synthetic.CompleteCall("synthetic-session", "deterministic output")
	syntheticManifest := synthetic.CallManifest()
	if !syntheticManifest.Synthetic || syntheticManifest.Provider != "scripted-provider" || syntheticManifest.HasRealCalls || !syntheticManifest.Honest {
		t.Fatalf("synthetic calls were presented as real model evidence: %+v", syntheticManifest)
	}
}

func TestBudgetMeterRequiresModelIdentityBeforeCalls(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 2)
	if err := meter.SetModelIdentity("", "model", "https://example.invalid"); err == nil {
		t.Fatal("empty provider identity was accepted")
	}
	if err := meter.SetModelIdentity("provider", "model", "https://example.invalid/v1/"); err != nil {
		t.Fatal(err)
	}
	if err := meter.SetModelIdentity("provider", "model", "https://example.invalid/v1"); err != nil {
		t.Fatalf("equivalent endpoint identity was not idempotent: %v", err)
	}
}

func TestBudgetMeterRejectsCurrencyMismatch(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 0.10, Currency: "CNY"}, 8)
	if err := meter.BeginCall(); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddMoney(contract.Money{Amount: 0.01, Currency: "USD"}); err == nil {
		t.Fatal("provider currency mismatch was accepted")
	}
	if meter.Status().StopReason != "currency-mismatch" {
		t.Fatalf("status = %+v", meter.Status())
	}
	if meter.Status().CostKnown {
		t.Fatalf("currency mismatch must make host budget cost unknown: %+v", meter.Status())
	}
	if err := meter.StartError(); err == nil || !strings.Contains(err.Error(), "currency-mismatch") {
		t.Fatalf("start error = %v, want currency mismatch", err)
	}
	manifest := meter.CallManifest()
	if len(manifest.Calls) != 1 || manifest.Calls[0].Cost.Currency != "USD" || manifest.Calls[0].Cost.Amount != 0.01 {
		t.Fatalf("provider-reported mismatch was not retained: %+v", manifest.Calls)
	}
}

func TestBudgetMeterExposesTypedHostStop(t *testing.T) {
	meter := NewNativeBudgetMeter(contract.Money{Amount: 0.01, Currency: "CNY"}, 2)
	if err := meter.BeginRoleCall("planner", "planner-session"); err != nil {
		t.Fatal(err)
	}
	if err := meter.AddCallMoney("planner-session", contract.Money{Amount: 0.01, Currency: "CNY"}); err != nil {
		t.Fatal(err)
	}
	err := meter.StartError()
	if err == nil || !IsBudgetStopError(err) {
		t.Fatalf("StartError() = %v, want typed Host budget stop", err)
	}
	if !strings.Contains(err.Error(), "budget-exhausted") {
		t.Fatalf("budget stop lost reason: %v", err)
	}
}

func TestLegacyUSDCostOnlyReportsActualUSD(t *testing.T) {
	if got := legacyUSDCost(contract.Money{Amount: 0.04, Currency: "CNY"}); got != 0 {
		t.Fatalf("CNY cost was mislabeled as USD: %f", got)
	}
	if got := legacyUSDCost(contract.Money{Amount: 0.01, Currency: "USD"}); got != 0.01 {
		t.Fatalf("USD cost = %f, want 0.01", got)
	}
}

func TestNormalizeCurrencyAcceptsRenminbiSymbolsAndCodes(t *testing.T) {
	for _, value := range []string{"¥", "￥", "RMB", "CNY", " cny "} {
		if got := normalizeCurrency(value); got != "CNY" {
			t.Fatalf("normalizeCurrency(%q) = %q, want CNY", value, got)
		}
	}
	for _, value := range []string{"$", "USD", " usd "} {
		if got := normalizeCurrency(value); got != "USD" {
			t.Fatalf("normalizeCurrency(%q) = %q, want USD", value, got)
		}
	}
}

func TestParseCheckerFailsClosed(t *testing.T) {
	result, err := parseCheckResult(`{"verdict":"repair","findings":[{"id":"f","severity":"error","summary":"failed edge","evidence_ref":"pytest","reproducible":true}]}`, "checker", "call")
	if err != nil || result.Verdict != "repair" || len(result.Findings) != 1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := parseCheckResult(`{"verdict":"looks-good","findings":[]}`, "checker", "call"); err == nil {
		t.Fatal("unsupported verdict was accepted")
	}
	result, err = parseCheckResult(`{"verdict":"pass","findings":[],"evidence_ref":"three harness tests passed"}`, "checker", "call")
	if err != nil || len(result.EvidenceRefs) != 1 || result.EvidenceRefs[0] != "three harness tests passed" {
		t.Fatalf("top-level checker evidence was not preserved: result=%+v err=%v", result, err)
	}
	if _, err := parseCheckResult(`{"verdict":"pass","findings":[],"approved_scope":["secret.txt"]}`, "checker", "call"); err == nil {
		t.Fatal("authority-bearing unknown checker field was accepted")
	}
}

func TestCheckerFormatRepairPreservesRecognizedSemantics(t *testing.T) {
	invalid := `{"verdict":"pass","findings":[],"evidence_refs":["harness passed"],"evidence_refs_note":"extra prose"}`
	if _, err := parseCheckResult(invalid, "checker", "call"); err == nil {
		t.Fatal("strict checker parser accepted an unknown field")
	}
	original, err := parseCheckResultLenient(invalid, "checker", "call")
	if err != nil {
		t.Fatal(err)
	}
	repaired, err := parseCheckResult(`{"verdict":"pass","findings":[],"evidence_refs":["harness passed"]}`, "checker", "call")
	if err != nil || !sameCheckerSemantics(original, repaired) {
		t.Fatalf("checker repair did not preserve recognized semantics: repaired=%+v err=%v", repaired, err)
	}
	repaired.Verdict = "needs_human_review"
	if sameCheckerSemantics(original, repaired) {
		t.Fatal("checker repair was allowed to change the recognized verdict")
	}
	prompt := checkerRepairPrompt(checker.Input{Phase: "postcheck", CallID: "postcheck-1"}, invalid, `json: unknown field "evidence_refs_note"`)
	for _, want := range []string{"Checker format repair", "Do not call tools", "add findings", "Exact schema", "evidence_refs_note"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("checker repair prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestWorkerPromptKeepsVerificationOwnedByHarness(t *testing.T) {
	prompt, err := workerPrompt(minimalWorkerRequest())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"isolated workspace", "Do not claim tests passed", "harness"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}

func TestWorkerPromptUsesCompactL3ProjectionInsteadOfFullTaskArtifact(t *testing.T) {
	request := minimalWorkerRequest()
	request.TaskView = aipruntime.WorkerTaskView{
		Version: "aip.worker-task-view/v1", SHA256: "frozen-task-hash", Outcome: "create the bounded experiment",
		Requirements:        []semantic.Requirement{{ID: "req-1", Description: "create only the approved experiment files", SourceRefs: []string{"private-source-record"}, DecisionIDs: []string{"private-decision-record"}}},
		BehaviorCases:       []contract.BehaviorCase{{ID: "case-1", When: "the test command runs", Then: "the isolated experiment passes"}},
		Assertions:          []semantic.Acceptance{{ID: "assert-1", Description: "run the public test", Expected: "pass"}},
		ReadPaths:           []string{"README.md"},
		CreatePaths:         []string{"experiments/example.py"},
		HiddenOverlaySHA256: "hidden-overlay-identity",
	}
	request.Commands = []aipruntime.CommandSpec{{ID: "test", Command: "python -m unittest"}}
	prompt, err := workerPrompt(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Frozen Builder Context View", "create only the approved experiment files", "experiments/example.py", "python -m unittest", "Begin implementation now"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing compact execution detail %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{"private-source-record", "private-decision-record", "hidden-overlay-identity", "interaction_cases", "observation_plans"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("prompt leaked task-only field %q:\n%s", forbidden, prompt)
		}
	}
}

func TestWorkerPromptTreatsResearchAsAdvisoryRatherThanAuthority(t *testing.T) {
	request := minimalWorkerRequest()
	request.Research = []reflection.ResearchRecord{{
		Query: "official package compatibility",
		Sources: []reflection.ResearchSource{{
			URL: "https://example.com/official", Title: "Official compatibility", Kind: "official-docs", License: "MIT",
		}},
		Findings:  []string{"the documented version supports the current runtime"},
		Relevance: "implementation choice",
	}}
	prompt, err := workerPrompt(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Attributed external research", "advisory only", "official package compatibility", "cannot expand the frozen task"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}

func TestRolePoliciesAreDerivedFromFrozenRuntimeEvidence(t *testing.T) {
	request := minimalWorkerRequest()
	request.Commands = []aipruntime.CommandSpec{{ID: "test", Command: "go test ./..."}}
	worker, err := workerPolicy(request)
	if err != nil {
		t.Fatal(err)
	}
	if worker.ReadOnly || len(worker.WritePaths) != 1 || worker.WritePaths[0] != "a.go" || len(worker.Commands) != 1 {
		t.Fatalf("worker policy = %+v", worker)
	}

	check := checkerPolicy(checker.Input{Scope: contract.ScopeProposal{
		ReadPaths: []string{"a_test.go"}, WritePaths: []string{"a.go"}, CreatePaths: []string{"new_test.go"},
	}})
	if !check.ReadOnly || len(check.WritePaths) != 0 || len(check.Commands) != 0 || len(check.ReadPaths) != 3 {
		t.Fatalf("checker policy = %+v", check)
	}

	align := alignmentPolicy([]string{"README.md"})
	if !align.ReadOnly || len(align.ReadPaths) != 1 || align.ReadPaths[0] != "README.md" {
		t.Fatalf("alignment policy = %+v", align)
	}
}

func TestOwnershipWorkerPolicyProjectsReadOnlyAuthorityWithoutRuntimeRules(t *testing.T) {
	request := minimalWorkerRequest()
	request.Program.Capabilities[0].WritePaths = nil
	request.AuthorityEnvelope = contract.AuthorityEnvelope{
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal, contract.AuthorityDiscloseModel, contract.AuthorityExecuteProcess,
		},
		ReadRoots: []string{"."},
	}
	request.Commands = []aipruntime.CommandSpec{{ID: "inspect", Command: "project-tool inspect"}}
	policy, err := workerPolicy(request)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.ReadOnly || !policy.AllowDynamicCommands {
		t.Fatalf("read-only Authority did not reach the Worker gate: %+v", policy)
	}
}

func TestVerifierCandidatePreservesMechanicallyRelevantMode(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"mode":"existing_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"45s","when":"parsed","then":"45"}],"public_test_patch":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Mode != contract.VerificationExistingFailure || len(candidate.Cases) != 1 || candidate.PublicTestPatch != "" {
		t.Fatalf("verifier candidate = %+v", candidate)
	}
}

func TestVerifierCandidateAcceptsBehaviorCasesAliasWithoutWeakeningCases(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"mode":"existing_failure","behavior_cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"input","when":"checked","then":"result"}],"public_test_patch":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidate.Cases) != 1 || candidate.Cases[0].ID != "positive" || len(candidate.BehaviorCasesAlias) != 0 {
		t.Fatalf("behavior_cases alias was not normalized: %+v", candidate)
	}
}

func TestVerifierCandidateRejectsConflictingBehaviorCaseAliases(t *testing.T) {
	_, err := parseVerifierCandidate(`{"mode":"existing_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"input","when":"checked","then":"one"}],"behavior_cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"input","when":"checked","then":"two"}],"public_test_patch":""}`)
	if err == nil || !strings.Contains(err.Error(), "must not conflict") {
		t.Fatalf("conflicting behavior case aliases were accepted: %v", err)
	}
}

func TestVerifierCandidateUsesLatestParsableAssistantMessage(t *testing.T) {
	messages := []string{
		"Now producing the final output.\n```json\n" +
			`{"mode":"generated_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"old code","when":"checked","then":"new function exists"}],"interaction_cases":[],"observation_plans":[],"public_test_patch":"--- a/test_app.py\n+++ b/test_app.py\n"}` +
			"\n```",
		"Verification complete. The new tests cover the requested behavior.",
	}
	candidate, raw, err := parseVerifierCandidateMessages(messages)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.Mode != contract.VerificationGeneratedFailure || candidate.PublicTestPatch == "" {
		t.Fatalf("candidate = %+v", candidate)
	}
	if raw != messages[0] {
		t.Fatalf("selected candidate source = %q", raw)
	}
}

func TestVerifierCandidateAcceptsCompletePublicTestSource(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"mode":"generated_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"old code","when":"checked","then":"new behavior exists"}],"interaction_cases":[],"observation_plans":[],"public_test_path":"test_app.py","public_test_source":"def test_new_behavior():\n    assert app() == 1\n","public_test_patch":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if candidate.PublicTestPath != "test_app.py" || candidate.PublicTestSource == "" || candidate.PublicTestPatch != "" {
		t.Fatalf("source candidate = %+v", candidate)
	}

	_, err = parseVerifierCandidate(`{"mode":"existing_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"old code","when":"checked","then":"new behavior exists"}],"interaction_cases":[],"observation_plans":[],"public_test_path":"test_app.py","public_test_source":"changed","public_test_patch":""}`)
	if err == nil || !strings.Contains(err.Error(), "frozen existing oracle") {
		t.Fatalf("existing_failure accepted replacement source: %v", err)
	}
}

func TestVerifierCandidateSelectsOneApprovedCommandWhenSeveralExist(t *testing.T) {
	candidate := verifierCandidate{
		Mode:      contract.VerificationRegressionOnly,
		CommandID: "verify-tests",
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "an input", When: "processed", Then: "the requested result is returned"},
			{ID: "regression", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorRegression, Given: "the baseline", When: "verified", Then: "existing behavior remains green"},
		},
	}
	input := aipruntime.VerifierInput{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "return the requested result"}}},
		Commands: []aipruntime.CommandSpec{
			{ID: "compile", Command: "python -m compileall src"},
			{ID: "verify-tests", Command: "python tests/test_feature.py"},
		},
	}
	if err := validateVerifierCandidate(input, candidate); err != nil {
		t.Fatalf("explicit approved command was rejected: %v", err)
	}
	candidate.CommandID = ""
	if err := validateVerifierCandidate(input, normalizeVerifierCandidate(input, candidate)); err == nil || !strings.Contains(err.Error(), "select one verification command") {
		t.Fatalf("ambiguous command selection was accepted: %v", err)
	}
	candidate.CommandID = "not-approved"
	if err := validateVerifierCandidate(input, candidate); err == nil || !strings.Contains(err.Error(), "unknown verification command") {
		t.Fatalf("unknown command selection was accepted: %v", err)
	}
}

func TestGreenfieldVerifierModeCanBeMechanicallyInferred(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"missing module","when":"tested","then":"feature works"}],"interaction_cases":[],"observation_plans":[],"public_test_path":"test_app.py","public_test_source":"def test_feature(): pass\n","public_test_patch":""}`)
	if err != nil {
		t.Fatal(err)
	}
	candidate = normalizeVerifierCandidate(aipruntime.VerifierInput{Greenfield: true}, candidate)
	if candidate.Mode != contract.VerificationGeneratedFailure {
		t.Fatalf("greenfield mode = %q", candidate.Mode)
	}
	if err := validateVerifierCandidate(aipruntime.VerifierInput{Greenfield: false}, verifierCandidate{Cases: candidate.Cases}); err == nil || !strings.Contains(err.Error(), "unsupported verifier mode") {
		t.Fatalf("non-greenfield missing mode was accepted: %v", err)
	}
}

func TestVerifierCandidatePreservesPublicInteractionContract(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"mode":"generated_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"login form","when":"submitted","then":"feedback"}],"interaction_cases":[{"id":"login","requirement_ids":["req-1"],"behavior_ids":["positive"],"plan_id":"web","actions":[{"id":"open","kind":"navigate","path":"/"}],"assertions":[{"id":"feedback","kind":"exists","selector":{"role":"status"}}]}],"observation_plans":[{"id":"web","target":"web","start_command_id":"serve","case_ids":["login"],"manual_fallback":true}],"public_test_patch":""}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidate.InteractionCases) != 1 || len(candidate.ObservationPlans) != 1 || candidate.ObservationPlans[0].StartCommandID != "serve" {
		t.Fatalf("interaction candidate = %+v", candidate)
	}
}

func TestVerifierCandidateRejectsObservationPlanWithoutCases(t *testing.T) {
	_, err := parseVerifierCandidate(`{"mode":"generated_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"login form","when":"submitted","then":"welcome"}],"interaction_cases":[],"observation_plans":[{"id":"web","target":"web","start_command_id":"serve","case_ids":[],"manual_fallback":true}],"public_test_patch":"--- a/test.ps1\n+++ b/test.ps1\n"}`)
	if err == nil || !strings.Contains(err.Error(), "observation plan") {
		t.Fatalf("candidate accepted an observation plan with no cases: %v", err)
	}
}

func TestVerifierCandidateCannotReplaceRequiredObservationWithSourceTest(t *testing.T) {
	candidate, err := parseVerifierCandidate(`{"mode":"generated_failure","cases":[{"id":"positive","requirement_ids":["req-1"],"kind":"positive","given":"login form","when":"submitted","then":"welcome"},{"id":"boundary","requirement_ids":["req-1"],"kind":"boundary","given":"missing input","when":"submitted","then":"validation"}],"interaction_cases":[],"observation_plans":[],"public_test_patch":"--- a/test.ps1\n+++ b/test.ps1\n"}`)
	if err != nil {
		t.Fatal(err)
	}
	err = validateVerifierCandidate(aipruntime.VerifierInput{
		Intent:                  contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "the page displays the result"}}},
		Baseline:                []aipruntime.CommandResult{{ID: "test", ExitCode: 0}},
		ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWeb, StartCommandID: "serve", Required: true}},
	}, candidate)
	if err == nil || !strings.Contains(err.Error(), "observation-required") {
		t.Fatalf("required runtime observation was replaced by a source test: %v", err)
	}
}

func TestNormalizeVerifierCandidateDropsRedundantPatchForRequiredObservation(t *testing.T) {
	input := aipruntime.VerifierInput{ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWeb, StartCommandID: "serve", Required: true}}}
	candidate := verifierCandidate{
		ObservationPlans: []contract.ObservationPlan{{ID: "web", Target: contract.ObservationWeb, StartCommandID: "serve", CaseIDs: []string{"login"}}},
		PublicTestPatch:  "diff --git a/test.ps1 b/test.ps1\n",
	}
	normalized := normalizeVerifierCandidate(input, candidate)
	if normalized.PublicTestPatch != "" {
		t.Fatalf("required runtime observation retained a redundant model-authored oracle: %q", normalized.PublicTestPatch)
	}
	input.ObservationCapabilities[0].Required = false
	if got := normalizeVerifierCandidate(input, candidate).PublicTestPatch; got != candidate.PublicTestPatch {
		t.Fatalf("optional observation changed a valid source-test proposal: %q", got)
	}
}

func TestNormalizeVerifierCandidateCanonicalizesAccessibleNameAlias(t *testing.T) {
	input := aipruntime.VerifierInput{ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWindows, StartCommandID: "start", Required: true}}}
	candidate := verifierCandidate{
		InteractionCases: []contract.InteractionCase{{
			ID: "counter", PlanID: "windows", Assertions: []contract.InteractionAssertion{{
				ID: "display", Kind: contract.InteractionEquals,
				Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"},
				Property: "accessible_name", Expected: "Count: 1",
			}},
		}},
		ObservationPlans: []contract.ObservationPlan{{ID: "windows", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"counter"}}},
	}
	normalized := normalizeVerifierCandidate(input, candidate)
	if got := normalized.InteractionCases[0].Assertions[0].Property; got != "name" {
		t.Fatalf("accessible-name alias was not canonicalized: %q", got)
	}
}

func TestVerifierPromptDoesNotDependOnLegacyProgram(t *testing.T) {
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Intent:                  contract.IntentDraft{ID: "intent-1", RawRequest: "fix parser", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "parse suffixes"}}},
		Scope:                   contract.ScopeProposal{ReadPaths: []string{"parser.py", "test_parser.py"}},
		AllowedTestPaths:        []string{"test_parser.py"},
		ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWeb, StartCommandID: "serve"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prompt, "Canonical Program:") || !strings.Contains(prompt, "parse suffixes") || !strings.Contains(prompt, "test_parser.py") || !strings.Contains(prompt, `"start_command_id":"serve"`) || !strings.Contains(prompt, `"command_id":"verification-command-id"`) {
		t.Fatalf("pre-compile verifier prompt used the wrong authority:\n%s", prompt)
	}
	if strings.Contains(prompt, "127.0.0.1") || strings.Contains(prompt, "executable") {
		t.Fatalf("verifier prompt leaked runtime start details:\n%s", prompt)
	}
	for _, exactField := range []string{`"behavior_ids"`, `"plan_id"`, `"case_ids"`, `"start_command_id"`, `"kind":"navigate"`} {
		if !strings.Contains(prompt, exactField) {
			t.Fatalf("verifier prompt omitted interaction schema field %s:\n%s", exactField, prompt)
		}
	}
	if !strings.Contains(prompt, "must not contain kind, given, when, then") {
		t.Fatalf("verifier prompt did not forbid behavior fields on interaction cases:\n%s", prompt)
	}
	for _, rule := range []string{"Reuse approved test helpers", "arbitrary line counts", "AST node counts", "keyword presence"} {
		if !strings.Contains(prompt, rule) {
			t.Fatalf("verifier prompt omitted exact-preservation oracle rule %q:\n%s", rule, prompt)
		}
	}
	for _, rule := range []string{"read-only project tools", "authorized by your runtime policy", "Do not run commands", "smallest practical public test", "Do not build a complete test suite"} {
		if !strings.Contains(prompt, rule) {
			t.Fatalf("verifier prompt omitted bounded-output rule %q:\n%s", rule, prompt)
		}
	}
	if !strings.Contains(prompt, "every behavior case must reference at least one confirmed requirement ID") || !strings.Contains(prompt, "empty requirement_ids") {
		t.Fatalf("verifier prompt did not forbid unanchored behavior cases:\n%s", prompt)
	}
	if !strings.Contains(prompt, "failure directly proves the requested new or changed behavior is absent") || !strings.Contains(prompt, "artificial baseline failure") {
		t.Fatalf("verifier prompt did not separate fail-to-pass behavior from pass-to-pass regression evidence:\n%s", prompt)
	}
	if !strings.Contains(prompt, "Actions execute in array order") || !strings.Contains(prompt, "begin with navigate") || !strings.Contains(prompt, "Windows case that only checks the state") || !strings.Contains(prompt, "presence-only assertions") || !strings.Contains(prompt, "not accessible_name") || !strings.Contains(prompt, "Do not guess selectors") {
		t.Fatalf("verifier prompt omitted executable ordering or selector evidence rules:\n%s", prompt)
	}
}

func TestGenericRolePromptsDoNotAnchorConcreteToolchains(t *testing.T) {
	methodPrompt, err := methodGraphPromptWithInputs(
		graph.FrozenTask{Goal: "produce a local result", Requirements: []string{"preserve the confirmed constraints"}},
		graph.TaskVector{Scope: 2}, nil,
		aipruntime.ExecutionCapabilities{Version: aipruntime.ExecutionCapabilitiesVersion, AvailableExecutables: []string{"host-check"}},
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := verifierPrompt(aipruntime.VerifierInput{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "produce the confirmed local result"}}},
		Scope:  contract.ScopeProposal{ReadPaths: []string{"input.dat"}, CreatePaths: []string{"output/result.dat"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prompts := map[string]string{
		"alignment": alignmentPrompt("produce a local result", nil, nil),
		"method":    methodPrompt,
		"verifier":  verifier,
	}
	for name, prompt := range prompts {
		lower := strings.ToLower(prompt)
		for _, forbidden := range []string{
			"python3.8", "python -m", "unittest discover", "pytest-style", "node, npm", "go test", "pytorch", "huggingface", "q-learning", "sarsa",
		} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("%s prompt anchored concrete toolchain %q:\n%s", name, forbidden, prompt)
			}
		}
	}
}

func TestVerifierPromptIncludesExactHarnessTestRunnerWithoutExecutablePath(t *testing.T) {
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Intent: contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "archive old documents"}}},
		Commands: []aipruntime.CommandSpec{{
			ID: "python-unittest", Command: "python -B -m unittest discover -s . -p test_*.py -q",
			ExecutableOverride: `D:\managed\python.exe`,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"verification_commands"`, `"id":"python-unittest"`, `python -B -m unittest discover -s . -p test_*.py -q`, "must be collected and executed by the exact selected Harness command"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("verifier prompt omitted Harness runner evidence %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, `D:\managed\python.exe`) || strings.Contains(prompt, "executable_override") {
		t.Fatalf("verifier prompt leaked the managed executable path:\n%s", prompt)
	}
}

func TestVerifierRepairPromptKeepsCommandProjectionHostSafe(t *testing.T) {
	prompt, err := verifierRepairPrompt(aipruntime.VerifierInput{
		Commands: []aipruntime.CommandSpec{{
			ID: "verify-tests", Command: "python tests/test_feature.py",
			ExecutableOverride: `C:\private-toolchain\python.exe`,
		}},
	}, `{}`, "missing command_id")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, `"id":"verify-tests"`) || !strings.Contains(prompt, `"command":"python tests/test_feature.py"`) {
		t.Fatalf("repair prompt omitted the approved command projection:\n%s", prompt)
	}
	if strings.Contains(prompt, "private-toolchain") || strings.Contains(prompt, "executable_override") {
		t.Fatalf("repair prompt leaked Host-owned executable details:\n%s", prompt)
	}
}

func TestVerifierPromptIncludesHarnessObservationReference(t *testing.T) {
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Intent:                  contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "login confirms access"}}},
		ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWeb, StartCommandID: "serve", Required: true}},
		ObservationReferences: []aipruntime.ObservationReference{{
			Target: contract.ObservationWeb, StartCommandID: "serve", Snapshot: "- button \"Sign in\"\n- alert: Waiting", SnapshotSHA256: "snapshot-hash",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"observation_references"`, `button \"Sign in\"`, `alert: Waiting`, "Harness-produced facts", "exactly match an element"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("verifier prompt omitted observation reference %q:\n%s", want, prompt)
		}
	}
}

func TestVerifierPromptIncludesFrozenGuidanceDecisions(t *testing.T) {
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Intent: contract.IntentDraft{
			ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "return file advice"}},
			Decisions: []contract.GuidanceDecision{{
				QuestionID: "unknown-boundary", Selected: "archive records unused for 365 days or more",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "archive records unused for 365 days or more") {
		t.Fatalf("verifier prompt omitted a frozen user decision:\n%s", prompt)
	}
}

func TestVerifierPromptIncludesOnlyApprovedPublicTestSource(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test_parser.py"), []byte("def test_parser():\n    assert parse('x') == 'x'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.py"), []byte("do_not_expose = True\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Intent:           contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "parser keeps suffix"}}},
		Scope:            contract.ScopeProposal{ProjectRoot: root},
		AllowedTestPaths: []string{"test_parser.py"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "def test_parser") || !strings.Contains(prompt, "parse('x')") {
		t.Fatalf("approved test source was missing from verifier context:\n%s", prompt)
	}
	if strings.Contains(prompt, "do_not_expose") {
		t.Fatalf("unapproved file leaked into verifier context:\n%s", prompt)
	}
}

func TestVerifierPromptUsesCompleteSourceForGreenfieldTest(t *testing.T) {
	prompt, err := verifierPrompt(aipruntime.VerifierInput{
		Greenfield:       true,
		Intent:           contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "new behavior"}}},
		AllowedTestPaths: []string{"experiments/feature/test_feature.py"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"approved greenfield test path", "return the complete new file", "leave public_test_patch empty"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("greenfield verifier prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestVerifierAcceptsApprovedGreenfieldCommandOracleWithoutTestPatch(t *testing.T) {
	input := aipruntime.VerifierInput{
		Intent:     contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "generate the requested artifact"}}},
		Commands:   []aipruntime.CommandSpec{{ID: "artifact-oracle", Command: "verify-output"}},
		Greenfield: true, CommandOracleIDs: []string{"artifact-oracle"},
	}
	candidate := verifierCandidate{
		Mode: contract.VerificationExistingFailure, CommandID: "artifact-oracle",
		Cases: []contract.BehaviorCase{
			{ID: "positive", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "missing artifact", When: "verified", Then: "fails"},
			{ID: "boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "valid source", When: "verified", Then: "matches"},
		},
	}
	if err := validateVerifierCandidate(input, candidate); err != nil {
		t.Fatalf("approved greenfield command oracle was rejected: %v", err)
	}
	candidate.CommandID = "other-command"
	if err := validateVerifierCandidate(input, candidate); err == nil {
		t.Fatal("unapproved greenfield command oracle was accepted")
	}
	prompt, err := verifierPrompt(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"command_oracle_ids", "artifact-oracle", "without a public test artifact"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("verifier prompt omitted %q: %s", want, prompt)
		}
	}
}

func TestCriticPromptRequiresTrustedSemanticOracles(t *testing.T) {
	prompt := criticPrompt(aipruntime.CriticInput{PublicTestPatch: []byte("diff --git a/test_feature.py b/test_feature.py\n+# frozen public assertion")})
	for _, required := range []string{"Reuse approved test helpers", "arbitrary line counts", "AST node counts", "keyword presence", "frozen public assertion", "same cases array", "existing frozen BehaviorCase", "byte-for-byte"} {
		if !strings.Contains(prompt, required) {
			t.Fatalf("critic prompt omitted oracle discipline %q", required)
		}
	}
}

func TestCriticPatchRepairPromptPreservesCounterexampleAndUsesMechanicalEvidence(t *testing.T) {
	input := aipruntime.CriticInput{
		Intent: contract.IntentDraft{ID: "intent-1"}, AllowedTestPaths: []string{"tests/test_feature.py"},
		PublicTestPatch: []byte("diff --git a/tests/test_feature.py b/tests/test_feature.py\n+# frozen public baseline"),
	}
	invalid := aipruntime.CriticResult{
		Cases:       []contract.BehaviorCase{{ID: "edge", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "run", Then: "safe"}},
		HiddenPatch: []byte("@@ -99 +99 @@"), SessionID: "first-session",
	}
	prompt := criticPatchRepairPrompt(input, invalid, "git apply --check failed")
	for _, want := range []string{"one bounded", "new isolated session", "Preserve cases", "frozen public baseline", "git apply --check failed", "tests/test_feature.py", "Do not return a no-gap claim"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("critic patch repair prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestVerifierFormatRepairPromptIsSinglePurposeAndSchemaBound(t *testing.T) {
	prompt, err := verifierRepairPrompt(aipruntime.VerifierInput{
		Intent:                  contract.IntentDraft{ID: "intent-1", Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "login works"}}},
		ObservationCapabilities: []aipruntime.ObservationCapability{{Target: contract.ObservationWeb, StartCommandID: "serve"}},
	}, `{"interaction_cases":[{"kind":"positive"}]}`, `json: unknown field "kind"`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"format repair", "Do not call tools", `unknown field \"kind\"`, `"behavior_ids"`, `"case_ids"`, `"public_test_patch":""`, "Windows launch-state assertion", "presence-only", "accessible_name to name"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("repair prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestVerifierParseFailureAllowsBoundedPublicArtifactReconstruction(t *testing.T) {
	parseErr := io.ErrUnexpectedEOF
	if !verifierRepairMayReplacePublicArtifact(false, parseErr) {
		t.Fatal("truncated, unparsed verifier output could not reconstruct its missing public test artifact")
	}
	if verifierRepairMayReplacePublicArtifact(true, parseErr) {
		t.Fatal("a parsed verifier candidate gained artifact replacement authority from a format error")
	}
	prompt, err := verifierRepairPrompt(aipruntime.VerifierInput{
		Intent:           contract.IntentDraft{ID: "intent-1"},
		Greenfield:       true,
		AllowedTestPaths: []string{"experiments/demo/test_demo.py"},
	}, `{"mode":"generated_failure","cases":[`, parseErr.Error(), verifierRepairMayReplacePublicArtifact(false, parseErr))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "Choose exactly one public test representation") || !strings.Contains(prompt, "experiments/demo/test_demo.py") {
		t.Fatalf("parse repair prompt did not authorize bounded test reconstruction:\n%s", prompt)
	}
}

func TestVerifierRepairMayCompleteCoverageWithoutChangingBehavior(t *testing.T) {
	original := verifierCandidate{Mode: contract.VerificationGeneratedFailure, PublicTestPatch: "same patch", Cases: []contract.BehaviorCase{{
		ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive,
		Given: "a record", When: "the function runs", Then: "it returns advice",
	}}}
	repaired := original
	repaired.Cases = append([]contract.BehaviorCase(nil), original.Cases...)
	repaired.Cases[0].RequirementIDs = []string{"req-1", "req-2"}
	if err := validateVerifierRepairPreservesAuthority(original, repaired); err != nil {
		t.Fatalf("coverage-only repair was rejected: %v", err)
	}
	repaired.Cases[0].Then = "it returns a different result"
	if err := validateVerifierRepairPreservesAuthority(original, repaired); err == nil {
		t.Fatal("repair changed the frozen expected behavior")
	}
}

func TestVerifierRepairCanReplaceOnlyAnUnapplicablePublicPatch(t *testing.T) {
	original := verifierCandidate{Mode: contract.VerificationGeneratedFailure, PublicTestPatch: "invalid patch", Cases: []contract.BehaviorCase{{
		ID: "case-1", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive,
		Given: "a record", When: "the function runs", Then: "it returns advice",
	}}}
	repaired := original
	repaired.PublicTestPatch = "diff --git a/test.py b/test.py\n"
	if err := validateVerifierRepairPreservesAuthority(original, repaired, true); err != nil {
		t.Fatalf("mechanical patch repair was rejected: %v", err)
	}
	if err := validateVerifierRepairPreservesAuthority(original, repaired); err == nil {
		t.Fatal("repair replaced a patch without a mechanical preflight failure")
	}
	repaired.Cases = append([]contract.BehaviorCase(nil), original.Cases...)
	repaired.Cases[0].Then = "it returns a different result"
	if err := validateVerifierRepairPreservesAuthority(original, repaired, true); err == nil {
		t.Fatal("mechanical patch repair changed the frozen expected behavior")
	}
}

func TestVerifierRepairMayResolveMutuallyExclusivePublicTestRepresentations(t *testing.T) {
	_, parseErr := parseVerifierCandidate(`{
		"mode":"generated_failure",
		"cases":[{"id":"case-1","requirement_ids":["req-1"],"kind":"positive","given":"a record","when":"the function runs","then":"it returns advice"}],
		"interaction_cases":[],
		"observation_plans":[],
		"public_test_path":"tests/test_feature.py",
		"public_test_source":"def test_feature():\n    assert False\n",
		"public_test_patch":"diff --git a/tests/test_feature.py b/tests/test_feature.py\n"
	}`)
	if parseErr == nil {
		t.Fatal("candidate with both public test representations was accepted")
	}
	if !isVerifierPublicArtifactRepairError(parseErr) {
		t.Fatalf("representation conflict was not classified as repairable: %v", parseErr)
	}
	prompt, err := verifierRepairPrompt(aipruntime.VerifierInput{
		Intent:           contract.IntentDraft{ID: "intent-1"},
		AllowedTestPaths: []string{"tests/test_feature.py"},
	}, `{}`, parseErr.Error(), true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Choose exactly one public test representation",
		"leaving public_test_patch empty",
		"clear public_test_path and public_test_source",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("representation repair prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestVerifierPublicTestPatchPreflightRejectsUnapplicableDiff(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test.py"), []byte("value = 'baseline'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{{"init"}, {"add", "test.py"}, {"-c", "user.name=AIP", "-c", "user.email=aip@example.invalid", "commit", "-m", "baseline"}} {
		command := exec.Command("git", arguments...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", arguments, err, output)
		}
	}
	input := aipruntime.VerifierInput{Scope: contract.ScopeProposal{ProjectRoot: root}}
	candidate := verifierCandidate{PublicTestPatch: "diff --git a/test.py b/test.py\n--- a/test.py\n+++ b/test.py\n@@ -1 +1 @@\n-value = 'missing'\n+value = 'changed'\n"}
	err := preflightVerifierPublicTestPatch(input, candidate)
	if err == nil || !isVerifierPatchPreflightError(err) || !strings.Contains(err.Error(), "patch does not apply") {
		t.Fatalf("unapplicable patch preflight = %v", err)
	}
}

func TestVerifierMaterializesCompletePublicTestSourceIntoApplicablePatch(t *testing.T) {
	root := t.TempDir()
	baseline := "\"\"\"Baseline fixture.\"\"\"\n\nimport unittest\nfrom app import app\n\n\nclass FixtureBaseline(unittest.TestCase):\n    def test_fixture(self):\n        self.assertTrue(callable(app))\n"
	if err := os.WriteFile(filepath.Join(root, "test_app.py"), []byte(baseline), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{{"init"}, {"add", "test_app.py"}, {"-c", "user.name=AIP", "-c", "user.email=aip@example.invalid", "commit", "-m", "baseline"}} {
		command := exec.Command("git", arguments...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", arguments, err, output)
		}
	}
	input := aipruntime.VerifierInput{
		Scope:            contract.ScopeProposal{ProjectRoot: root},
		AllowedTestPaths: []string{"test_app.py"},
	}
	candidate := verifierCandidate{
		Mode:             contract.VerificationGeneratedFailure,
		PublicTestPath:   "test_app.py",
		PublicTestSource: strings.Replace(baseline, "from app import app\n", "from app import app\n\nFROZEN_EXPECTED = 1\n", 1) + "\nclass NewBehavior(unittest.TestCase):\n    def test_new_behavior(self):\n        self.assertEqual(app(), FROZEN_EXPECTED)\n",
	}
	materialized, err := materializeVerifierPublicTestSource(input, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if materialized.PublicTestPath != "" || materialized.PublicTestSource != "" {
		t.Fatalf("model source remained authoritative after materialization: %+v", materialized)
	}
	if !strings.Contains(materialized.PublicTestPatch, "diff --git a/test_app.py b/test_app.py") {
		t.Fatalf("materialized patch missing trusted path header:\n%s", materialized.PublicTestPatch)
	}
	if err := preflightVerifierPublicTestPatch(input, materialized); err != nil {
		t.Fatalf("host-generated replacement patch did not apply: %v\n%s", err, materialized.PublicTestPatch)
	}
}

func TestVerifierMaterializesCompleteSourceForApprovedGreenfieldTest(t *testing.T) {
	root := t.TempDir()
	input := aipruntime.VerifierInput{
		Greenfield:       true,
		Scope:            contract.ScopeProposal{ProjectRoot: root},
		AllowedTestPaths: []string{"experiments/feature/test_feature.py"},
	}
	candidate := verifierCandidate{
		Mode:             contract.VerificationGeneratedFailure,
		PublicTestPath:   "experiments/feature/test_feature.py",
		PublicTestSource: "import unittest\n\nclass FeatureTest(unittest.TestCase):\n    def test_feature(self):\n        self.fail('not implemented')\n",
	}
	materialized, err := materializeVerifierPublicTestSource(input, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if materialized.PublicTestPath != "" || materialized.PublicTestSource != "" {
		t.Fatalf("greenfield source remained authoritative after materialization: %+v", materialized)
	}
	for _, want := range []string{
		"diff --git a/experiments/feature/test_feature.py b/experiments/feature/test_feature.py",
		"--- /dev/null",
		"+++ b/experiments/feature/test_feature.py",
		"+class FeatureTest",
	} {
		if !strings.Contains(materialized.PublicTestPatch, want) {
			t.Fatalf("greenfield patch missing %q:\n%s", want, materialized.PublicTestPatch)
		}
	}
}

func TestVerifierRejectsCompleteSourceForUnapprovedPath(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test_app.py"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := aipruntime.VerifierInput{
		Scope:            contract.ScopeProposal{ProjectRoot: root},
		AllowedTestPaths: []string{"test_app.py"},
	}
	_, err := materializeVerifierPublicTestSource(input, verifierCandidate{
		Mode:             contract.VerificationGeneratedFailure,
		PublicTestPath:   "../outside.py",
		PublicTestSource: "changed\n",
	})
	if err == nil || !isVerifierPatchPreflightError(err) || !strings.Contains(err.Error(), "approved public test source") {
		t.Fatalf("unapproved complete source path = %v", err)
	}
}

func TestVerifierPublicTestPatchPreflightRejectsUnrequestedWallClockOracle(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "test_app.py"), []byte("def test_baseline():\n    assert True\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{{"init"}, {"add", "test_app.py"}, {"-c", "user.name=AIP", "-c", "user.email=aip@example.invalid", "commit", "-m", "baseline"}} {
		command := exec.Command("git", arguments...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", arguments, err, output)
		}
	}
	patch := "diff --git a/test_app.py b/test_app.py\n--- a/test_app.py\n+++ b/test_app.py\n@@ -1,2 +1,5 @@\n+from datetime import date\n+\n def test_baseline():\n     assert True\n+    assert date.today()\n"
	input := aipruntime.VerifierInput{
		Intent: contract.IntentDraft{Goal: "return deterministic advice for supplied metadata"},
		Scope:  contract.ScopeProposal{ProjectRoot: root},
	}
	err := preflightVerifierPublicTestPatch(input, verifierCandidate{PublicTestPatch: patch})
	if err == nil || !isVerifierPatchPreflightError(err) || !strings.Contains(err.Error(), "unrequested wall-clock") {
		t.Fatalf("wall-clock preflight = %v", err)
	}

	input.Intent.Goal = "show the current date from the real system clock"
	if err := preflightVerifierPublicTestPatch(input, verifierCandidate{PublicTestPatch: patch}); err != nil {
		t.Fatalf("explicit current-date behavior was rejected: %v", err)
	}
}

func TestCriticCandidateIsStructuredAndFailsClosed(t *testing.T) {
	candidate, err := parseCriticCandidate(`{"cases":[{"id":"edge","requirement_ids":["req-1"],"kind":"boundary","given":"edge","when":"run","then":"safe"}],"hidden_test_patch":"diff --git a/test.py b/test.py\n","no_gap_reason":""}`)
	if err != nil || len(candidate.Cases) != 1 || candidate.HiddenTestPatch == "" || candidate.NoGapReason != "" {
		t.Fatalf("critic candidate=%+v err=%v", candidate, err)
	}
	if _, err := parseCriticCandidate(`{"cases":[],"hidden_test_patch":"","no_gap_reason":""}`); !errors.Is(err, aipruntime.ErrAcceptanceCriticInconclusive) {
		t.Fatal("empty critic output was accepted")
	}
	if _, err := parseCriticCandidate(`{"cases":[{"id":"edge","requirement_ids":["req-1"],"kind":"boundary","given":"edge","when":"run","then":"safe"}],"hidden_test_patch":"","no_gap_reason":""}`); err == nil || errors.Is(err, aipruntime.ErrAcceptanceCriticInconclusive) {
		t.Fatalf("incomplete counterexample must remain a hard semantic failure: %v", err)
	}
}

func TestCriticMaterializesCompleteHiddenTestSourceIntoApplicablePatch(t *testing.T) {
	baseline := "def test_public_behavior():\n    assert feature() == 'public'\n"
	input := aipruntime.CriticInput{
		AllowedTestPaths: []string{"tests/test_feature.py"},
		PublicTestSources: []aipruntime.CriticTestSource{{
			Path: "tests/test_feature.py", Content: baseline,
		}},
	}
	candidate, err := parseCriticCandidate(`{"cases":[{"id":"edge","requirement_ids":["req-1"],"kind":"boundary","given":"edge","when":"run","then":"safe"}],"interaction_cases":[],"hidden_test_path":"tests/test_feature.py","hidden_test_source":"def test_public_behavior():\n    assert feature() == 'public'\n\ndef test_hidden_boundary():\n    assert feature('edge') == 'safe'\n","hidden_test_patch":"","no_gap_reason":""}`)
	if err != nil {
		t.Fatal(err)
	}
	materialized, err := materializeCriticHiddenTestSource(input, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if materialized.HiddenTestPath != "" || materialized.HiddenTestSource != "" {
		t.Fatalf("model source remained authoritative after materialization: %+v", materialized)
	}
	if !strings.Contains(materialized.HiddenTestPatch, "diff --git a/tests/test_feature.py b/tests/test_feature.py") ||
		!strings.Contains(materialized.HiddenTestPatch, "+def test_hidden_boundary():") {
		t.Fatalf("host-generated hidden patch is incomplete:\n%s", materialized.HiddenTestPatch)
	}
}

func TestCriticCompleteHiddenTestSourceCannotEscapeApprovedSnapshot(t *testing.T) {
	input := aipruntime.CriticInput{
		AllowedTestPaths:  []string{"tests/test_feature.py"},
		PublicTestSources: []aipruntime.CriticTestSource{{Path: "tests/test_feature.py", Content: "def test_public(): pass\n"}},
	}
	_, err := materializeCriticHiddenTestSource(input, criticCandidate{
		HiddenTestPath: "tests/test_other.py", HiddenTestSource: "def test_hidden(): pass\n",
	})
	if err == nil || !strings.Contains(err.Error(), "approved public test source") {
		t.Fatalf("unapproved complete hidden source was accepted: %v", err)
	}
}

func TestCriticCompleteHiddenTestSourceCannotRewriteFrozenPublicTest(t *testing.T) {
	input := aipruntime.CriticInput{
		AllowedTestPaths: []string{"tests/test_feature.py"},
		PublicTestSources: []aipruntime.CriticTestSource{{
			Path: "tests/test_feature.py", Content: "def test_public():\n    assert feature() == 'public'\n",
		}},
	}
	_, err := materializeCriticHiddenTestSource(input, criticCandidate{
		HiddenTestPath:   "tests/test_feature.py",
		HiddenTestSource: "def test_public():\n    assert feature() == 'weakened'\n\ndef test_hidden():\n    assert feature('edge') == 'safe'\n",
	})
	if err == nil || !strings.Contains(err.Error(), "must preserve every frozen public line") {
		t.Fatalf("Critic rewrote frozen public acceptance: %v", err)
	}
}

func TestCriticCandidateCanProposeHiddenInteractionWithoutNewPlan(t *testing.T) {
	candidate, err := parseCriticCandidate(`{"cases":[],"interaction_cases":[{"id":"hidden-empty","requirement_ids":["req-1"],"behavior_ids":["boundary"],"plan_id":"web","actions":[{"id":"open","kind":"navigate","path":"/empty"}],"assertions":[{"id":"status","kind":"contains","selector":{"role":"status"},"expected":"Empty"}]}],"hidden_test_patch":"","no_gap_reason":""}`)
	if err != nil || len(candidate.InteractionCases) != 1 || candidate.InteractionCases[0].PlanID != "web" {
		t.Fatalf("hidden interaction candidate=%+v err=%v", candidate, err)
	}
}

func TestCriticCandidateRejectsUnknownBehaviorReferenceBeforeRuntime(t *testing.T) {
	input := aipruntime.CriticInput{
		Intent: contract.IntentDraft{Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "increment once"}}},
		AcceptancePlan: contract.AcceptancePlan{
			Cases:            []contract.BehaviorCase{{ID: "increment-once", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "zero", When: "incremented", Then: "one"}},
			InteractionCases: []contract.InteractionCase{{ID: "public", PlanID: "windows", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"increment-once"}}},
			ObservationPlans: []contract.ObservationPlan{{ID: "windows", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"public"}}},
		},
	}
	candidate := criticCandidate{InteractionCases: []contract.InteractionCase{{
		ID: "increment-three", PlanID: "windows", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"case-increment-three"},
		Actions:    []contract.InteractionAction{{ID: "invoke", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}},
		Assertions: []contract.InteractionAssertion{{ID: "count", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"}, Expected: "Count: 3"}},
	}}}
	if err := validateCriticCandidate(input, candidate); err == nil || !strings.Contains(err.Error(), "unknown behavior") {
		t.Fatalf("unknown behavior reference was accepted: %v", err)
	}
}

func TestCriticCandidateAllowsHiddenInteractionToReferenceItsCounterexampleCase(t *testing.T) {
	input := aipruntime.CriticInput{
		Intent: contract.IntentDraft{Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "increment once"}}},
		AcceptancePlan: contract.AcceptancePlan{
			Cases:            []contract.BehaviorCase{{ID: "public", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorPositive, Given: "zero", When: "clicked", Then: "one"}},
			ObservationPlans: []contract.ObservationPlan{{ID: "windows", Target: contract.ObservationWindows, StartCommandID: "start", CaseIDs: []string{"public-interaction"}}},
		},
	}
	candidate := criticCandidate{
		Cases: []contract.BehaviorCase{{ID: "hidden-boundary", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "one", When: "clicked", Then: "two"}},
		InteractionCases: []contract.InteractionCase{{
			ID: "increment-two", PlanID: "windows", RequirementIDs: []string{"req-1"}, BehaviorIDs: []string{"hidden-boundary"},
			Actions:    []contract.InteractionAction{{ID: "invoke", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}},
			Assertions: []contract.InteractionAssertion{{ID: "count", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"}, Expected: "Count: 2"}},
		}},
	}
	if err := validateCriticCandidate(input, candidate); err != nil {
		t.Fatalf("critic-owned behavior case was rejected: %v", err)
	}
}

func TestCriticContractRepairMayOnlyRemapFrozenReferences(t *testing.T) {
	input := aipruntime.CriticInput{}
	original := criticCandidate{InteractionCases: []contract.InteractionCase{{
		ID: "increment-three", PlanID: "unknown", RequirementIDs: []string{"unknown"}, BehaviorIDs: []string{"unknown"},
		Actions:    []contract.InteractionAction{{ID: "invoke", Kind: contract.InteractionInvoke, Selector: contract.InteractionSelector{AutomationID: "IncrementButton"}}},
		Assertions: []contract.InteractionAssertion{{ID: "count", Kind: contract.InteractionEquals, Selector: contract.InteractionSelector{AutomationID: "CounterDisplay"}, Expected: "Count: 3"}},
	}}}
	repaired := original
	repaired.InteractionCases = append([]contract.InteractionCase(nil), original.InteractionCases...)
	repaired.InteractionCases[0].RequirementIDs = []string{"req-1"}
	repaired.InteractionCases[0].BehaviorIDs = []string{"increment-once"}
	repaired.InteractionCases[0].PlanID = "windows"
	if err := validateCriticContractRepairPreservesCounterexample(input, original, repaired); err != nil {
		t.Fatalf("reference-only repair was rejected: %v", err)
	}
	repaired.InteractionCases[0].Assertions = []contract.InteractionAssertion{{ID: "count", Kind: contract.InteractionEquals, Expected: "Count: 2"}}
	if err := validateCriticContractRepairPreservesCounterexample(input, original, repaired); err == nil {
		t.Fatal("critic repair changed the counterexample assertion")
	}
}

func TestCriticContractRepairMayRestoreFrozenLinesButNotChangeHiddenInsertion(t *testing.T) {
	const path = "tests/test_feature.py"
	const public = "def test_public():\n    assert feature() == 'public'\n"
	const hidden = "\ndef test_hidden_boundary():\n    assert feature('edge') == 'safe'\n"
	input := aipruntime.CriticInput{PublicTestSources: []aipruntime.CriticTestSource{{Path: path, Content: public}}}
	original := criticCandidate{
		Cases:            []contract.BehaviorCase{{ID: "edge", RequirementIDs: []string{"unknown"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "run", Then: "safe"}},
		HiddenTestPath:   path,
		HiddenTestSource: "def test_public():\n    assert feature() == 'weakened'\n" + hidden,
	}
	repaired := original
	repaired.Cases = append([]contract.BehaviorCase(nil), original.Cases...)
	repaired.Cases[0].RequirementIDs = []string{"req-1"}
	repaired.HiddenTestSource = public + hidden
	if err := validateCriticContractRepairPreservesCounterexample(input, original, repaired); err != nil {
		t.Fatalf("frozen-line restoration was rejected: %v", err)
	}
	if _, err := materializeCriticHiddenTestSource(input, repaired); err != nil {
		t.Fatalf("validated repair did not materialize: %v", err)
	}

	repaired.HiddenTestSource = public + "\ndef test_hidden_boundary():\n    assert feature('edge') == 'weakened'\n"
	if err := validateCriticContractRepairPreservesCounterexample(input, original, repaired); err == nil {
		t.Fatal("critic repair changed the hidden assertion")
	}
}

func TestRestoreCriticFrozenSourceDropsModifiedPublicLines(t *testing.T) {
	const path = "tests/test_feature.py"
	const public = "def test_public():\n    assert feature() == 'public'\n"
	const hidden = "\ndef test_hidden_boundary():\n    assert feature('edge') == 'safe'\n"
	input := aipruntime.CriticInput{PublicTestSources: []aipruntime.CriticTestSource{{Path: path, Content: public}}}
	candidate := criticCandidate{
		HiddenTestPath:   path,
		HiddenTestSource: "def test_public():\n    assert feature() == 'rewritten'\n" + hidden,
	}
	restored, err := restoreCriticFrozenSource(input, candidate)
	if err != nil {
		t.Fatalf("restoreCriticFrozenSource() error = %v", err)
	}
	if got, want := restored.HiddenTestSource, public+hidden; got != want {
		t.Fatalf("restored hidden source = %q, want %q", got, want)
	}
	if !preservesFrozenLinesByInsertion(public, restored.HiddenTestSource) {
		t.Fatal("restored hidden source no longer preserves the frozen public lines")
	}
}

func TestRestoreCriticFrozenSourceRejectsRewriteWithoutIndependentInsertion(t *testing.T) {
	const path = "tests/test_feature.py"
	const public = "def test_public():\n    assert feature() == 'public'\n"
	input := aipruntime.CriticInput{PublicTestSources: []aipruntime.CriticTestSource{{Path: path, Content: public}}}
	_, err := restoreCriticFrozenSource(input, criticCandidate{
		HiddenTestPath:   path,
		HiddenTestSource: "def test_public():\n    assert feature() == 'rewritten'\n",
	})
	if err == nil || !strings.Contains(err.Error(), "independently preservable insertion") {
		t.Fatalf("rewrite without an independent insertion was restored: %v", err)
	}
}

func TestRestoreCriticCandidateIfPossibleAvoidsModelRepairForRecoverableSource(t *testing.T) {
	const path = "tests/test_feature.py"
	const public = "def test_public():\n    assert feature() == 'public'\n"
	const hidden = "\ndef test_hidden_boundary():\n    assert feature('edge') == 'safe'\n"
	input := aipruntime.CriticInput{
		Intent:            contract.IntentDraft{Requirements: []contract.IntentRequirement{{ID: "req-1", Description: "feature stays safe"}}},
		PublicTestSources: []aipruntime.CriticTestSource{{Path: path, Content: public}},
	}
	candidate := criticCandidate{
		Cases:            []contract.BehaviorCase{{ID: "edge", RequirementIDs: []string{"req-1"}, Kind: contract.BehaviorBoundary, Given: "edge", When: "run", Then: "safe"}},
		HiddenTestPath:   path,
		HiddenTestSource: "def test_public():\n    assert feature() == 'rewritten'\n" + hidden,
	}
	_, initialErr := materializeCriticHiddenTestSource(input, candidate)
	if initialErr == nil || !criticSourceMayBeRestored(initialErr) {
		t.Fatalf("candidate did not produce the expected restoreable error: %v", initialErr)
	}
	restored, err := restoreCriticCandidateIfPossible(input, candidate, initialErr, true)
	if err != nil {
		t.Fatalf("restoreCriticCandidateIfPossible() error = %v", err)
	}
	if restored.HiddenTestPath != "" || restored.HiddenTestSource != "" {
		t.Fatalf("restored candidate was not materialized: %#v", restored)
	}
	if !strings.Contains(restored.HiddenTestPatch, "test_hidden_boundary") {
		t.Fatalf("materialized hidden patch lost the inserted assertion: %q", restored.HiddenTestPatch)
	}
}

func TestCriticFormatRepairPromptFailsClosedWithinFrozenAuthority(t *testing.T) {
	input := aipruntime.CriticInput{
		Intent:           contract.IntentDraft{ID: "intent-1"},
		AllowedTestPaths: []string{"tests/test_feature.py"},
	}
	prompt := criticRepairPrompt(input, `{cases:[bad json]}`, `invalid character 'a'`)
	for _, want := range []string{
		"AIP Critic format repair",
		"do not call tools",
		"one valid JSON object only",
		"tests/test_feature.py",
		"invalid character",
		"explicit no-gap reason",
		"replace only requirement_ids, behavior_ids, and plan_id",
		"actions, selectors, values, assertions, expected results, and hidden_test_patch exactly",
		"restore every frozen public line exactly",
		"retaining every pure inserted hidden line",
		`"behavior_ids":["..."]`,
		`"plan_id":"..."`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("critic repair prompt missing %q:\n%s", want, prompt)
		}
	}
}
