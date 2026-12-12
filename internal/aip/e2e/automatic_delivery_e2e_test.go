package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestExportOriginalsAfterRestartDoesNotOverwriteLaterWork(t *testing.T) {
	h, store, wg, og, request, source, before, deps := automaticDeliveryFixture(t, false, "")
	request.Authority = authority.Selection{Profile: authority.Auto}
	first, err := h.HandleTurn(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	h, err = host.New(deps)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.InspectRun(first.ConversationID, first.RunID)
	if err != nil || receipt.View.BackupCount != 1 {
		t.Fatalf("restored backup count: %+v %v", receipt.View, err)
	}
	dir := t.TempDir()
	if _, err := h.ExportBackups("another-conversation", first.RunID, first.DeliveryID, dir); err == nil {
		t.Fatal("another conversation could export private originals")
	}
	project := filepath.Join(source, "config", "app.json")
	if err := os.WriteFile(project, []byte("later edit"), 0600); err != nil {
		t.Fatal(err)
	}
	exported, err := h.ExportBackups(first.ConversationID, first.RunID, first.DeliveryID, dir)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(exported, "config", "app.json")); err != nil || string(data) != string(before) {
		t.Fatalf("original not recoverable: %q %v", data, err)
	}
	if data, err := os.ReadFile(project); err != nil || string(data) != "later edit" {
		t.Fatalf("project changed while exporting: %q %v", data, err)
	}
	delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delivery.ApplicationItems()[0].BackupPath, []byte("wrong bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ExportBackups(first.ConversationID, first.RunID, first.DeliveryID, dir); err == nil {
		t.Fatal("changed backup was exported as the original")
	}
}

func TestCustomReviewAppliesOnlyWhenRequested(t *testing.T) {
	h, _, _, _, req, source, before, _ := automaticDeliveryFixture(t, false, "")
	req.Authority = authority.Selection{Profile: authority.Custom, Options: &authority.WorkspaceOptions{}}
	ctx := context.Background()
	first, err := h.HandleTurn(ctx, req)
	if err != nil || first.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("expected a reviewable result without enabling commands: %v, %v", first.Delivery, err)
	}
	if got, err := os.ReadFile(filepath.Join(source, "config", "app.json")); err != nil || string(got) != before {
		t.Fatal("manual review wrote to the project before approval")
	}
	applied, err := h.ApplyDelivery(ctx, first.ConversationID, first.RunID, first.DeliveryID)
	if err != nil || applied.Delivery != outcome.Delivered || applied.View.BackupCount != 1 {
		t.Fatalf("manual application did not preserve original: %v, %v", applied.Delivery, err)
	}
}

func TestAutomaticNoChangeDeliveryDoesNotClaimProjectWasModified(t *testing.T) {
	_, store, wg, og, request, source, before, dependencies := automaticDeliveryFixture(t, false, "")
	request.Authority = authority.Selection{Profile: authority.Auto}
	worker := testutil.NewMock("worker", testutil.Turn{Text: "I changed the requested settings."})
	var err error
	dependencies.Engine, err = execution.NewEngine(worker)
	if err != nil {
		t.Fatal(err)
	}
	dependencies.Harness = &outageHarness{failure: errors.New("independent inspection unavailable")}
	h, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := h.HandleTurn(context.Background(), request)
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered || receipt.Verification != outcome.Unverified {
		t.Fatalf("no-change delivery changed policy: %+v %v", receipt, err)
	}
	delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
	if err != nil || !delivery.ApplicationPlanned() || len(delivery.ApplicationItems()) != 0 {
		t.Fatalf("no-change application facts = %+v %v", delivery, err)
	}
	data, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(data) != before {
		t.Fatal("no-change delivery modified the source", err)
	}
	if strings.Contains(receipt.View.Summary, "已应用") || strings.Contains(receipt.View.Summary, "已备份") || !strings.Contains(receipt.View.Summary, "没有文件改动") {
		t.Fatalf("worker narrative replaced actual application facts: %+v", receipt.View)
	}
	restored, err := h.InspectRun(request.ConversationID, receipt.RunID)
	if err != nil || restored.View.Summary != receipt.View.Summary {
		t.Fatalf("restored no-change delivery lost its facts: %+v %v", restored, err)
	}
}

func TestAutomaticDeliverySeparatesInspectionOutageFromStoppedOrFailedWork(t *testing.T) {
	for _, mode := range []string{"outage", "invalid-result", "cancelled", "observed-failure", "review-first"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, store, wg, og, request, source, before, dependencies := automaticDeliveryFixture(t, false, "")
			request.Authority = authority.Selection{Profile: authority.Auto}
			harness := &outageHarness{failure: errors.New("independent report unavailable")}
			if mode == "review-first" {
				decider := dependencies.Decider.(fixedDecider)
				decider.result.Contract.CandidateOnly = true
			}
			if mode == "invalid-result" {
				harness.failure = outcome.ErrInspectionResult
			}
			if mode == "cancelled" {
				harness.cancel = cancel
			}
			if mode == "observed-failure" {
				harness.findings = []outcome.Finding{{ID: "counterexample", Condition: "export is enabled", Status: outcome.FindingFail}}
			}
			dependencies.Harness = harness
			h, err := host.New(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := h.HandleTurn(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" || mode == "observed-failure" || mode == "review-first" {
				actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
				if err != nil || string(actual) != string(before) || receipt.Delivery == outcome.Delivered || receipt.RunStatus != work.RunBlocked {
					t.Fatalf("stopped or failed result was applied: %+v %v", receipt, err)
				}
				return
			}
			if receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered || receipt.Verification != outcome.Unverified {
				t.Fatalf("inspection outage overruled automatic delivery: %+v", receipt)
			}
			delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
			if err != nil || len(delivery.ApplicationItems()) != 1 {
				t.Fatal("delivery backup missing", err)
			}
			backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
			if err != nil || string(backup) != string(before) {
				t.Fatal("original backup lost", err)
			}
			if !strings.Contains(receipt.View.Summary, "尚未验证") {
				t.Fatal("unverified delivery was misrepresented")
			}
		})
	}
}

type automaticDeliveryHarness struct {
	base       outcome.Harness
	partial    bool
	unverified bool
	conflict   string
	source     string
}

func (h automaticDeliveryHarness) Verify(ctx context.Context, request outcome.VerifyRequest) ([]outcome.Finding, error) {
	findings, err := h.base.Verify(ctx, request)
	if err != nil {
		return nil, err
	}
	if h.partial {
		findings = append(findings, outcome.Finding{ID: "external-check", Condition: "target environment behavior", Status: outcome.FindingUnavailable, Required: true})
	}
	if h.unverified {
		for i := range findings {
			findings[i].Status = outcome.FindingUnavailable
		}
	}
	if h.conflict != "" {
		err = os.WriteFile(filepath.Join(h.source, "config", "app.json"), []byte(h.conflict), 0600)
	}
	return findings, err
}

func TestAutomaticDeliveryAppliesAndBacksUpWithoutAnotherUserAction(t *testing.T) {
	for _, profile := range []authority.Profile{authority.Auto, authority.FullAccess} {
		for _, strength := range []outcome.VerificationStrength{outcome.Verified, outcome.PartiallyVerified, outcome.Unverified} {
			name := string(profile) + "-" + string(strength)
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				h, store, wg, og, request, source, before, dependencies := automaticDeliveryFixture(t, strength == outcome.PartiallyVerified, "")
				if strength == outcome.Unverified {
					// Reproduce the observed live failure: real inspection tooling,
					// but the report cites an ID it never received. Do not repair it.
					var findings []map[string]any
					for _, condition := range []string{"export is enabled", "export directory is output", "preserve unrelated configuration values"} {
						findings = append(findings, map[string]any{"id": condition, "condition": condition, "status": "pass", "scope": "artifact",
							"explanation": "The configuration looks correct.", "unverified_parts": []string{}, "observation_ids": []string{"call_01"}})
					}
					arguments, err := json.Marshal(map[string]any{"findings": findings})
					if err != nil {
						t.Fatal(err)
					}
					checker := testutil.NewMock("inspection",
						testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "actual-config-read", Name: "read_file", Arguments: `{"path":"config/app.json"}`}}},
						testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspection", Name: "aip_submit_inspection", Arguments: string(arguments)}}},
					)
					dependencies.Harness, err = outcome.NewInspectionHarness(checker)
					if err != nil {
						t.Fatal(err)
					}
					h, err = host.New(dependencies)
					if err != nil {
						t.Fatal(err)
					}
				}
				request.Authority = authority.Selection{Profile: profile}
				first, err := h.HandleTurn(ctx, request)
				if err != nil || first.RunStatus != work.RunCompleted || first.Delivery != outcome.Delivered {
					t.Fatalf("work still requires a second user action: %+v, %v", first, err)
				}
				if first.Verification != strength {
					t.Fatalf("application changed verification strength: %s, want %s", first.Verification, strength)
				}
				if first.View == nil || !strings.Contains(first.View.Summary, "已应用到项目") || !strings.Contains(first.View.Summary, "已备份") {
					t.Fatalf("public result hides actual delivery and recovery: %+v", first.View)
				}
				if strength == outcome.Unverified && (!strings.Contains(first.View.Summary, "尚未验证") || len(first.View.Limits) == 0) {
					t.Fatal("automatic application hid the verification limit")
				}
				actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
				if err != nil || string(actual) != correctConfig {
					t.Fatalf("project result=%q, %v", actual, err)
				}
				delivery, err := store.LoadDelivery(og, wg, first.RunID, first.DeliveryID)
				if err != nil {
					t.Fatal(err)
				}
				items := delivery.ApplicationItems()
				if len(items) != 1 || items[0].State != outcome.ApplicationApplied || items[0].BackupPath == "" {
					t.Fatalf("missing recoverable application: %+v", items)
				}
				backup, err := os.ReadFile(items[0].BackupPath)
				if err != nil || string(backup) != before {
					t.Fatalf("backup does not preserve original data: %q, %v", backup, err)
				}
				restarted, err := host.New(dependencies)
				if err != nil {
					t.Fatal(err)
				}
				restored, err := restarted.InspectRun(first.ConversationID, first.RunID)
				if err != nil || restored.Delivery != outcome.Delivered || restored.DeliveryID != first.DeliveryID {
					t.Fatalf("restart lost actual delivery: %+v, %v", restored, err)
				}
				const userEdit = "user changes after delivery\n"
				if err := os.WriteFile(filepath.Join(source, "config", "app.json"), []byte(userEdit), 0600); err != nil {
					t.Fatal(err)
				}
				replayed, err := restarted.HandleTurn(ctx, request)
				if err != nil || replayed.TurnID != first.TurnID || replayed.DeliveryID != first.DeliveryID {
					t.Fatalf("replay created another delivery: %+v, %v", replayed, err)
				}
				actual, err = os.ReadFile(filepath.Join(source, "config", "app.json"))
				if err != nil || string(actual) != userEdit {
					t.Fatalf("replay overwrote later user data: %q, %v", actual, err)
				}
			})
		}
	}
}

func TestWorkReceivesApplicationFactsWithoutOwningApplication(t *testing.T) {
	for _, profile := range []authority.Profile{authority.Auto, authority.FullAccess, authority.Protected} {
		t.Run(string(profile), func(t *testing.T) {
			_, _, _, _, request, source, before, dependencies := automaticDeliveryFixture(t, false, "")
			worker := testutil.NewMock("work", testutil.Turn{Text: "No implementation has been prepared."})
			dependencies.Engine = mustEngine(t, worker)
			h, err := host.New(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			request.Authority = authority.Selection{Profile: profile}
			result, err := h.HandleTurn(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			mode := "automatic_after_acceptance"
			if profile == authority.Protected {
				mode = "review"
			}
			assertApplicationContext(t, worker.Requests()[0], source, mode)
			if result.Delivery == outcome.Delivered {
				t.Fatal("application information promoted unaccepted work to delivered")
			}
			actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
			if err != nil || string(actual) != before {
				t.Fatal("application information changed the project")
			}
		})
	}
}

func assertApplicationContext(t *testing.T, request provider.Request, source, mode string) {
	t.Helper()
	var payload struct {
		Application struct {
			Owner       string `json:"owner"`
			Destination string `json:"destination"`
			Mode        string `json:"mode"`
		} `json:"result_application"`
		WriteRoots   []string `json:"authorized_write_roots"`
		Observations []string `json:"observations"`
	}
	if err := json.Unmarshal(currentTaskData(t, request.Messages), &payload); err != nil ||
		payload.Application.Owner != "AIP" || payload.Application.Destination != source || payload.Application.Mode != mode {
		t.Fatalf("work cannot distinguish preparation from product application: %+v %v", payload, err)
	}
	if !strings.Contains(strings.Join(payload.Observations, "\n"), "AIP backs up overwritten and deleted project files") {
		t.Fatal("the worker was not told that existing product application already preserves originals")
	}
	for _, root := range payload.WriteRoots {
		if root == source {
			t.Fatal("application facts granted the worker direct project writes")
		}
	}
}

func TestExecutionDoesNotPromiseUnavailableApplicationBackups(t *testing.T) {
	_, _, _, _, request, _, _, dependencies := automaticDeliveryFixture(t, false, "")
	request.Authority = authority.Selection{Profile: authority.Auto}
	worker := testutil.NewMock("work", testutil.Turn{Text: "No implementation has been prepared."})
	dependencies.Engine, dependencies.ApplyManager = mustEngine(t, worker), nil
	h, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.HandleTurn(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(currentTaskData(t, worker.Requests()[0].Messages)), "AIP backs up overwritten and deleted project files") {
		t.Fatal("work was promised a product backup service that is not composed")
	}
}

func TestAutomaticDeliveryDoesNotOverwriteAConcurrentSourceChange(t *testing.T) {
	const userEdit = "concurrent user change\n"
	h, _, _, _, request, source, _, _ := automaticDeliveryFixture(t, false, userEdit)
	request.Authority = authority.Selection{Profile: authority.Auto}
	receipt, err := h.HandleTurn(context.Background(), request)
	if err != nil || receipt.Delivery != outcome.DeliveryCandidate || receipt.View == nil || !reflect.DeepEqual(receipt.View.Conflicts, []string{"config/app.json"}) {
		t.Fatalf("conflict was not retained as a candidate: %+v, %v", receipt, err)
	}
	if !strings.Contains(receipt.View.Summary, "冲突") || !strings.Contains(receipt.View.RequiredNext, "合并") {
		t.Fatalf("normal presentation hides why application stopped: %+v", receipt.View)
	}
	actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(actual) != userEdit {
		t.Fatalf("automatic application overwrote concurrent data: %q, %v", actual, err)
	}
}

func TestAutomaticDeliveryFollowsIsolatedRepairDiagnosis(t *testing.T) {
	ctx := context.Background()
	var dependencies host.Dependencies
	turns := []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"structural","explanation":"The current approach has repeatedly failed.","next_step":"Reconsider the responsible configuration before editing."}`}}}}
	h, source, store, wg, og, worker, critic := newRepairHost(t, repairCheckpointTurns(), turns, func(d *host.Dependencies) {
		manager, err := outcome.NewApplyManager(t.TempDir(), d.Store)
		if err != nil {
			t.Fatal(err)
		}
		d.ApplyManager = manager
		dependencies = *d
	})
	original, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: "repair-auto", RequestID: "first", UserInput: "Enable export; preserve other settings.", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}}
	receipt, err := h.HandleTurn(ctx, request)
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.Delivered || critic.CallCount() != 1 || worker.CallCount() != 6 {
		t.Fatalf("diagnosed work was not automatically delivered: %+v %v", receipt, err)
	}
	if !requestContains(worker.Requests()[4], "Reconsider the responsible configuration") {
		t.Fatal("further work did not receive the isolated diagnosis")
	}
	input := critic.Requests()[0].Messages[1].Content
	if !strings.Contains(input, "first broken version") || !strings.Contains(input, "second broken version") || strings.Contains(input, "definitely right") {
		t.Fatal("diagnosis lost failure facts or consumed worker self-justification")
	}
	actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(actual) != correctConfig {
		t.Fatalf("applied repair does not satisfy the goal: %q %v", actual, err)
	}
	if _, err := os.Stat(filepath.Join(source, "blind-patch.txt")); !os.IsNotExist(err) {
		t.Fatalf("blind queued patch reached the source: %v", err)
	}
	delivery, err := store.LoadDelivery(og, wg, receipt.RunID, receipt.DeliveryID)
	if err != nil || len(delivery.ApplicationItems()) != 1 {
		t.Fatalf("repair delivery unavailable: %v", err)
	}
	backup, err := os.ReadFile(delivery.ApplicationItems()[0].BackupPath)
	if err != nil || string(backup) != string(original) {
		t.Fatalf("backup contains a broken intermediate version: %v", err)
	}
	restarted, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := restarted.HandleTurn(ctx, request)
	if err != nil || replayed.DeliveryID != receipt.DeliveryID || replayed.Delivery != outcome.Delivered || worker.CallCount() != 6 || critic.CallCount() != 1 {
		t.Fatalf("restart repeated work or diagnosis: %+v %v", replayed, err)
	}
}

func TestAutomaticDeliveryRetainsAnExplicitCandidateOnlyTask(t *testing.T) {
	ctx := context.Background()
	source, root := copyFixture(t), t.TempDir()
	before, err := treeHash(source)
	if err != nil {
		t.Fatal(err)
	}
	parent := testutil.NewMock("parent", interactionTurn(`{"disposition":"run","message":"Prepare the result for review, without applying it.","task_contract":{"goal":"Enable export for review","observable_results":["export is enabled","export directory is output"],"candidate_only":true}}`))
	worker := testutil.NewMock("worker", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}}, testutil.Turn{Text: "The candidate is ready for review."})
	options := app.Options{InteractionProvider: parent, ExecutionProvider: worker, Harness: newAppConfigHarness(t, source), StateRoot: filepath.Join(root, "state"), CandidateRoot: filepath.Join(root, "candidates")}
	h, err := app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: "review", RequestID: "first", Workspace: source, Authority: authority.Selection{Profile: authority.Auto}, UserInput: "Prepare the change for review; do not apply it to my project yet."}
	first, err := h.HandleTurn(ctx, request)
	if err != nil || first.RunStatus != work.RunCompleted || first.Delivery != outcome.DeliveryCandidate {
		t.Fatalf("explicit review preference was not honored: %+v, %v", first, err)
	}
	if !strings.Contains(first.View.Summary, "尚未应用") || !strings.Contains(first.View.RequiredNext, "应用") {
		t.Fatalf("review result does not explain application status: %+v", first.View)
	}
	assertApplicationContext(t, worker.Requests()[0], source, "review")
	unusedParent, unusedWorker := testutil.NewMock("unused-parent"), testutil.NewMock("unused-worker")
	options.InteractionProvider, options.ExecutionProvider = unusedParent, unusedWorker
	h, err = app.Compose(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := h.HandleTurn(ctx, request)
	if err != nil || replayed.Delivery != outcome.DeliveryCandidate || unusedParent.CallCount() != 0 || unusedWorker.CallCount() != 0 {
		t.Fatalf("restart bypassed the review preference: %+v, %v", replayed, err)
	}
	if after, err := treeHash(source); err != nil || after != before {
		t.Fatalf("review-only task changed source: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(first.View.Candidate, "config", "app.json"))
	if err != nil || !json.Valid(data) || string(data) != correctConfig {
		t.Fatalf("review candidate is missing: %q, %v", data, err)
	}
	applied, err := h.ApplyDelivery(ctx, first.ConversationID, first.RunID, first.DeliveryID)
	if err != nil || applied.Delivery != outcome.Delivered {
		t.Fatalf("later explicit delivery is unavailable: %+v, %v", applied, err)
	}
}

func TestAutomaticUnverifiedDeliveryRetainsTheReviewPreference(t *testing.T) {
	_, _, _, _, request, source, before, dependencies := automaticDeliveryFixture(t, false, "")
	decider := dependencies.Decider.(fixedDecider)
	decider.result.Contract.CandidateOnly = true
	dependencies.Harness = automaticDeliveryHarness{base: newAppConfigHarness(t, source), unverified: true}
	h, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	request.Authority = authority.Selection{Profile: authority.Auto}
	receipt, err := h.HandleTurn(context.Background(), request)
	if err != nil || receipt.RunStatus != work.RunCompleted || receipt.Delivery != outcome.DeliveryCandidate || receipt.Verification != outcome.Unverified {
		t.Fatalf("unverified review-only work was applied or relabelled: %+v %v", receipt, err)
	}
	if !strings.Contains(receipt.View.Summary, "尚未应用") || !strings.Contains(receipt.View.RequiredNext, "应用") {
		t.Fatalf("verification status hid the review-only delivery: %+v", receipt.View)
	}
	actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil || string(actual) != before {
		t.Fatalf("review-only work changed original data: %q %v", actual, err)
	}
}

func TestAutomaticDeliveryDoesNotApplyBlockedOrProtectedWork(t *testing.T) {
	for _, cause := range []string{"protected", "inspection-cancelled", "known-failure"} {
		t.Run(cause, func(t *testing.T) {
			h, _, _, _, request, source, before, dependencies := automaticDeliveryFixture(t, false, "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request.Authority = authority.Selection{Profile: authority.Auto}
			wantStatus := work.RunBlocked
			if cause == "protected" {
				request.Authority.Profile = authority.Protected
			} else if cause == "known-failure" {
				dependencies.Engine = newScriptedEngine(t, engineScript{Content: "{}", WorkerMessage: "Done."})
				var err error
				h, err = host.New(dependencies)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				harness := &outageHarness{}
				if cause == "inspection-cancelled" {
					harness.cancel = cancel
				}
				dependencies.Harness = harness
				var err error
				h, err = host.New(dependencies)
				if err != nil {
					t.Fatal(err)
				}
			}
			receipt, err := h.HandleTurn(ctx, request)
			if err != nil || receipt.Delivery == outcome.Delivered || receipt.RunStatus != wantStatus {
				t.Fatalf("blocked work was applied: %+v, %v", receipt, err)
			}
			actual, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
			if err != nil || string(actual) != before {
				t.Fatalf("blocked work changed original data: %q, %v", actual, err)
			}
		})
	}
}

func automaticDeliveryFixture(t *testing.T, partial bool, conflict string) (*host.TurnHost, *state.Store, *work.Governor, *outcome.Governor, host.TurnRequest, string, string, host.Dependencies) {
	t.Helper()
	ctx := context.Background()
	source, stateRoot := copyFixture(t), t.TempDir()
	before, err := os.ReadFile(filepath.Join(source, "config", "app.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := state.NewStore(stateRoot)
	wg, ag, og := persistentGovernors(t, ctx, store)
	manager, err := outcome.NewApplyManager(stateRoot, store)
	if err != nil {
		t.Fatal(err)
	}
	draft := work.ContractDraft{Goal: "enable export", ObservableResults: []string{"export is enabled", "export directory is output"}, Constraints: []string{"preserve unrelated configuration values"}}
	if partial {
		draft.ObservableResults = append(draft.ObservableResults, "target environment behavior")
	}
	dependencies := host.Dependencies{
		Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "Enable export and preserve other settings.", Contract: &draft}},
		Engine:  newScriptedEngine(t, engineScript{WorkerMessage: "Updated the settings."}), Diagnoser: rejectingDiagnoser{},
		Harness: automaticDeliveryHarness{base: newAppConfigHarness(t, source), partial: partial, conflict: conflict, source: source},
		Store:   store, WorkGovernor: wg, AuthorityGovernor: ag, OutcomeGovernor: og, ApplyManager: manager,
		CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
	}
	h, err := host.New(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	return h, store, wg, og, host.TurnRequest{ConversationID: "automatic", RequestID: "first", UserInput: "Enable export and keep other settings unchanged.", Workspace: source}, source, string(before), dependencies
}
