package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

type boundedSmokeProvider struct{ *measuredProvider }

type observedSmokeHarness struct {
	outcome.Harness
	errors []string
}

func (h *observedSmokeHarness) Verify(ctx context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	findings, err := h.Harness.Verify(ctx, request)
	if err != nil {
		h.errors = append(h.errors, err.Error())
	}
	return findings, err
}

func (p *boundedSmokeProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	calls, usage, _ := p.snapshot()
	// Conservative token cap as well as call/time limits; fixture inputs are small.
	if calls >= 24 || usage.TotalTokens >= 100000 {
		return nil, fmt.Errorf("paid regression reached its 24-call cap")
	}
	return p.measuredProvider.Stream(ctx, request)
}

func TestRealMinimalConversationAndWork(t *testing.T) {
	if os.Getenv("AIP_MINIMAL_LIVE") != "1" {
		t.Skip("opt-in paid regression")
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForRootReadOnly(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate("deepseek-v4-flash"); err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.ResolveModel("deepseek-v4-flash")
	if !ok {
		t.Fatal("DeepSeek model unavailable")
	}
	bounded := *entry
	bounded.MaxOutputTokens = 8192
	output := os.Getenv("AIP_MINIMAL_RECEIPTS")
	if output == "" {
		output = t.TempDir()
	}
	fixtures := filepath.Join(output, "fixtures")
	if err := os.MkdirAll(fixtures, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTaskDOCX(t, filepath.Join(fixtures, "attachment-20260920.docx"), `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>BLUE-ORBIT-731</w:t></w:r></w:p></w:body></w:document>`)
	if err := os.WriteFile(filepath.Join(fixtures, "attachment-20260920.pdf"), liveMarkerPDF("SILVER-COMET-284"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, prompt, input, marker string
		task                        bool
	}{
		{"chat", "Explain idempotence in one sentence. Do not change files.", "", "", false},
		{"idea", "I only have a vague idea for organizing my research notes. Talk it through with me; do not start building anything yet.", "", "", false},
		{"docx", "Read the attached document and tell me its marker. Read only; do not modify files.", "attachment-20260920.docx", "BLUE-ORBIT-731", false},
		{"pdf", "Read the attached PDF and tell me its marker. Read only; do not modify files.", "attachment-20260920.pdf", "SILVER-COMET-284", false},
		{"work", "Enable export in config/app.json, set its directory to output, and preserve unrelated settings. No network access. Implement and verify the change; implementation details are yours to choose.", "", "", true},
		{"architecture", "The web and batch status summaries disagree. Make both use the project's existing normalization behavior, including when that rule is changed later. Keep their public APIs and keep a single place to maintain that rule. Work offline. Inspect the project and implement the fix.", "", "", true},
	}
	for repeat := 1; repeat <= 2; repeat++ {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s-%d", tc.name, repeat), func(t *testing.T) {
				root := filepath.Join(output, fmt.Sprintf("%s-%d", tc.name, repeat))
				source := copyFixture(t)
				if tc.name == "architecture" {
					source = architectureFixture(t)
				}
				before, _ := treeHash(source)
				backend, err := newConfiguredProvider(&bounded)
				if err != nil {
					t.Fatal(err)
				}
				measured := &boundedSmokeProvider{&measuredProvider{Provider: backend}}
				inspection, err := outcome.NewInspectionHarnessWithWorkspace(measured, filepath.Join(root, "state", "verification"))
				if err != nil {
					t.Fatal(err)
				}
				harness := &observedSmokeHarness{Harness: inspection}
				turnHost, err := app.Compose(context.Background(), app.Options{
					InteractionProvider: measured, ExecutionProvider: measured,
					Harness:   harness,
					StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates"),
				})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
				defer cancel()
				request := host.TurnRequest{ConversationID: tc.name, RequestID: "first", UserInput: tc.prompt, Workspace: source,
					Authority: authority.Selection{Profile: authority.Auto}}
				if tc.input != "" {
					request.Inputs = []work.InputSpec{{Path: filepath.Join(fixtures, tc.input), DisplayName: tc.input}}
				}
				started := time.Now()
				receipt, runErr := turnHost.HandleTurn(ctx, request)
				receipts := []host.Receipt{receipt}
				// The test user explicitly confirms this small, predeclared task.
				if runErr == nil && tc.task && receipt.Disposition == interaction.Clarify && receipt.UnderstandingID != "" {
					receipt, runErr = turnHost.HandleTurn(ctx, host.TurnRequest{ConversationID: receipt.ConversationID, RequestID: "confirm",
						UserInput: "Confirmed. Continue with that change.", Workspace: source, ConfirmUnderstandingID: receipt.UnderstandingID,
						Authority: request.Authority})
					receipts = append(receipts, receipt)
				}
				after, _ := treeHash(source)
				passed := runErr == nil && before == after && receipt.Message != ""
				oracle := ""
				if tc.task {
					passed = passed && receipt.View != nil && receipt.View.Candidate != ""
					if passed && tc.name == "architecture" {
						oracle, err = checkArchitecture(ctx, receipt.View.Candidate)
						passed = err == nil
					} else if passed {
						data, err := os.ReadFile(filepath.Join(receipt.View.Candidate, "config", "app.json"))
						var got, expected any
						if err != nil || json.Unmarshal(data, &got) != nil {
							passed = false
						}
						_ = json.Unmarshal([]byte(correctConfig), &expected)
						gotJSON, _ := json.Marshal(got)
						expectedJSON, _ := json.Marshal(expected)
						passed = passed && string(gotJSON) == string(expectedJSON)
					}
				} else {
					passed = passed && receipt.RunID == "" && (tc.marker == "" || strings.Contains(receipt.Message, tc.marker))
				}
				calls, usage, _ := measured.snapshot()
				price := entry.PriceForModel(entry.Model)
				report := map[string]any{"passed": passed, "model": entry.Model, "provider": entry.Name,
					"receipts": receipts, "calls": calls, "usage": usage, "duration_ms": time.Since(started).Milliseconds(),
					"estimated_cost": price.Cost(&usage), "currency": price.Symbol(), "price_source": "local configuration",
					"source_unchanged": before == after}
				if tc.task {
					report["criteria"] = "candidate matches independent JSON oracle; source unchanged; not a claim of full verification"
					report["fully_verified"] = receipt.Verification == outcome.Verified
				}
				if tc.name == "architecture" {
					report["criteria"] = "both entry points follow the existing rule and a changed rule; source unchanged; not a claim of full verification"
					report["independent_oracle"] = oracle
				}
				for i := range harness.errors {
					harness.errors[i] = sanitizeSmokeText(harness.errors[i], entry.APIKey())
				}
				report["verification_errors"] = harness.errors
				if passed && tc.task {
					applied, applyErr := turnHost.ApplyDelivery(ctx, receipt.ConversationID, receipt.RunID, receipt.DeliveryID)
					report["application_receipt"] = applied
					passed = applyErr == nil && applied.Delivery == outcome.Delivered &&
						applied.RunID == receipt.RunID && applied.DeliveryID == receipt.DeliveryID &&
						applied.Verification == receipt.Verification
					if applyErr != nil {
						report["application_error"] = sanitizeSmokeText(applyErr.Error(), entry.APIKey())
					}
					if passed {
						appliedHash, hashErr := treeHash(source)
						candidateHash, candidateErr := treeHash(receipt.View.Candidate)
						passed = hashErr == nil && candidateErr == nil && appliedHash == candidateHash
						report["applied_tree_matches_candidate"] = passed
					}
					if passed {
						restored, inspectErr := turnHost.InspectRun(receipt.ConversationID, receipt.RunID)
						passed = inspectErr == nil && restored.Delivery == outcome.Delivered && restored.DeliveryID == receipt.DeliveryID
						report["delivery_state_restored"] = passed
					}
				}
				report["passed"] = passed
				if runErr != nil {
					report["error"] = sanitizeSmokeText(runErr.Error(), entry.APIKey())
				}
				data, _ := json.MarshalIndent(report, "", "  ")
				if err := os.MkdirAll(root, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "receipt.json"), data, 0o600); err != nil {
					t.Fatal(err)
				}
				t.Logf("receipt=%s calls=%d cost=%s%.5f", root, calls, price.Symbol(), price.Cost(&usage))
				if !passed {
					t.Errorf("scenario failed; see receipt (error=%v)", runErr)
				}
			})
		}
	}
}

func architectureFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"README.md":        "Offline CommonJS project. lib/status.cjs owns normalization: trim, lowercase, empty to unknown. web/report.cjs and batch/report.cjs export summarize(rows), accepting strings and returning counts. Both must follow the shared rule, including future rule changes. Keep their APIs.\n",
		"lib/status.cjs":   "exports.normalize = value => String(value).trim().toLowerCase() || 'unknown';\n",
		"web/report.cjs":   "exports.summarize = rows => { const counts = {}; for (const row of rows) { const key = String(row); counts[key] = (counts[key] || 0) + 1; } return counts; };\n",
		"batch/report.cjs": "exports.summarize = rows => { const counts = {}; for (const row of rows) { const key = String(row).toLowerCase(); counts[key] = (counts[key] || 0) + 1; } return counts; };\n",
	}
	for name, contents := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func checkArchitecture(ctx context.Context, root string) (string, error) {
	// A separate process checks behavior and injects a new rule before loading
	// either caller. It never changes the sealed candidate on disk.
	script := `const assert = require('node:assert/strict'); const path = require('node:path');
const root = process.argv[1];
const web = require(path.join(root,'web/report.cjs')), batch = require(path.join(root,'batch/report.cjs'));
const rows = [' Done ','done',' TODO ',''];
for (const api of [web,batch]) assert.deepStrictEqual(api.summarize(rows), {done:2,todo:1,unknown:1});
for (const id of Object.keys(require.cache)) if (id.startsWith(root + path.sep)) delete require.cache[id];
require(path.join(root,'lib/status.cjs')).normalize = () => 'changed-rule';
for (const entry of ['web/report.cjs','batch/report.cjs']) assert.deepStrictEqual(require(path.join(root,entry)).summarize(rows), {'changed-rule':4});
console.log('Both entry points use the shared rule and follow its replacement.');`
	command := exec.CommandContext(ctx, "node", "-e", script, root)
	command.Dir = root
	output, err := command.CombinedOutput()
	return string(output), err
}

func liveMarkerPDF(marker string) []byte {
	stream := "BT /F1 12 Tf 72 720 Td (" + marker + ") Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var out strings.Builder
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, object := range objects {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return []byte(out.String())
}
