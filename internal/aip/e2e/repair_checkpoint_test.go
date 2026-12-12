package e2e_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestSeparateChangesAfterSuccessfulProcess(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		output, want := "unrelated observation", 0
		if repeated {
			output, want = "same failure", 1
		}
		turns := []testutil.Turn{
			{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
			{ToolCalls: []provider.ToolCall{{ID: "c1", Name: "bash", Arguments: `{"command":"echo same failure; exit 1"}`}}},
			{ToolCalls: []provider.ToolCall{{ID: "ok", Name: "bash", Arguments: `{"command":"echo independent > other.dat"}`}}},
			{ToolCalls: []provider.ToolCall{{ID: "c2", Name: "bash", Arguments: `{"command":"echo ` + output + `; exit 1"}`}}},
			{Text: "prepared"},
		}
		review := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"unknown","explanation":"Check failed.","next_step":"Inspect the observation."}`}}}
		h, source, _, _, _, _, critic := newRepairHost(t, turns, []testutil.Turn{review})
		scope := rawRunScope(source)
		scope.Capabilities = append(scope.Capabilities, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
		receipt, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: customSelection(scope)})
		if err != nil || critic.CallCount() != want || receipt.RunStatus != work.RunCompleted {
			t.Fatalf("repeated=%t reviews=%d status=%s error=%v", repeated, critic.CallCount(), receipt.RunStatus, err)
		}
	}
}

func TestProcessObservationDoesNotReuseAnAlreadyReviewedFailure(t *testing.T) {
	write := func(id, value string) testutil.Turn {
		return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(value) + `}`}}}
	}
	command := func(id, cmd string) testutil.Turn {
		return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "bash", Arguments: `{"command":` + quoted(cmd) + `}`}}}
	}
	turns := []testutil.Turn{
		write("one", "broken"), command("check1", "echo first; exit 1"),
		write("two", "still broken"), command("check2", "echo second; exit 1"),
		write("fix", correctConfig), command("success", "echo result"),
		{ToolCalls: []provider.ToolCall{{ID: "docs", Name: "write_file", Arguments: `{"path":"notes.txt","content":"release"}`}}},
		command("observation", "echo different; exit 1"),
		testutil.ErrorTurn(errors.New("connection interrupted after a comparison")),
		write("three", "new change"), command("check3", "echo new; exit 1"),
		write("final", correctConfig), {Text: "prepared"},
	}
	finding := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"A changed version failed.","next_step":"Inspect the configuration."}`}}}
	var deps host.Dependencies
	h, source, _, _, _, _, critic := newRepairHost(t, turns, []testutil.Turn{finding, finding}, func(d *host.Dependencies) { deps = *d })
	scope := rawRunScope(source)
	scope.Capabilities = append(scope.Capabilities, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
	first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: customSelection(scope)})
	if err != nil || first.RunStatus != work.RunBlocked || critic.CallCount() != 1 {
		t.Fatalf("one later nonzero exit repeated a paid review: reviews=%d status=%s err=%v", critic.CallCount(), first.RunStatus, err)
	}
	h, err = host.New(deps)
	if err != nil {
		t.Fatal(err)
	}
	last, err := h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
	if err != nil || critic.CallCount() != 2 || last.RunStatus != work.RunCompleted {
		t.Fatalf("fresh pair across restart: reviews=%d status=%s err=%v", critic.CallCount(), last.RunStatus, err)
	}
	if input := critic.Requests()[1].Messages[1].Content; !strings.Contains(input, "different") || !strings.Contains(input, "new change") {
		t.Fatal("review did not use the fresh pair")
	}
}

func TestRepairDiagnosisRunsInsideOneAttemptBeforeThirdWrite(t *testing.T) {
	for _, scenario := range []string{"local", "structural", "non-code", "unknown", "no-change", "semantic", "large-asset", "changing-errors"} {
		t.Run(scenario, func(t *testing.T) {
			scope := outcome.RepairScope(scenario)
			if scenario == "large-asset" {
				scope = outcome.RepairStructural
			}
			turns := repairCheckpointTurns()
			if scenario == "changing-errors" {
				scope = outcome.RepairLocal
				turns[3].ToolCalls[0].Arguments = `{"path":"another-missing-check"}`
			}
			criticTurns := []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"` + string(scope) + `","explanation":"Inspect the owning configuration before another change.","next_step":"Recheck the responsible component."}`}}}}
			turnHost, source, store, workGov, outcomeGov, worker, critic := newRepairHost(t, turns, criticTurns, func(d *host.Dependencies) {
				if scenario == "large-asset" {
					source := d.Harness.(appConfigHarness).sourcePath
					if err := os.WriteFile(filepath.Join(source, "00-unrelated.bin"), make([]byte, 2<<20), 0600); err != nil {
						t.Fatal(err)
					}
					d.Harness = newAppConfigHarness(t, source)
				}
			})
			receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			if critic.CallCount() != 1 || receipt.AttemptID != "attempt-0001" {
				t.Fatalf("diagnostic checkpoint missing: receipt=%+v critic=%d", receipt, critic.CallCount())
			}
			if worker.CallCount() != 6 || receipt.RunStatus != work.RunCompleted || !requestContains(worker.Requests()[4], "Recheck the responsible component.") {
				t.Fatalf("diagnosed continuation=%+v calls=%d", receipt, worker.CallCount())
			}
			input := critic.Requests()[0].Messages[1].Content
			if !strings.Contains(input, "first broken version") || !strings.Contains(input, "second broken version") || strings.Contains(input, "definitely right") {
				t.Fatalf("diagnosis was not fact-isolated: %s", input)
			}
			evidence, err := store.LoadAttemptEvidence(outcomeGov, workGov, receipt.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, record := range evidence {
				if d, ok := record.RepairDiagnosis(); ok {
					wantSame := 2
					if scenario == "changing-errors" {
						wantSame = 1
					}
					found = len(d.AttemptIDs) == 1 && d.Metrics.SameFailureCount == wantSame
				}
				if fact, ok := record.ExecutionFact(); ok && fact.FileChange != nil && strings.HasSuffix(fact.FileChange.Path, "blind-patch.txt") {
					t.Fatal("queued patch ran before reconsideration")
				}
			}
			if !found {
				t.Fatal("diagnosis was not preserved under the actual Attempt")
			}
		})
	}
}

func repairCheckpointTurns() []testutil.Turn {
	return []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "write-one", Name: "write_file", Arguments: `{"path":"config/app.json","content":"first broken version"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "check-one", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
		{Text: "My previous architecture was definitely right.", ToolCalls: []provider.ToolCall{{ID: "write-two", Name: "write_file", Arguments: `{"path":"config/app.json","content":"second broken version"}`}}},
		{ToolCalls: []provider.ToolCall{
			{ID: "check-two", Name: "read_file", Arguments: `{"path":"missing-check"}`},
			{ID: "blind-patch", Name: "write_file", Arguments: `{"path":"blind-patch.txt","content":"must not run"}`},
		}},
		{ToolCalls: []provider.ToolCall{{ID: "informed-repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		{Text: "candidate prepared"},
	}
}

func TestRepairFailuresRemainAdjacentAcrossPauses(t *testing.T) {
	for _, cuts := range []int{1, 2} {
		t.Run(strings.Repeat("pause-", cuts), func(t *testing.T) {
			var turns, diagnoses []testutil.Turn
			for index, version := range []string{"first", "second", "third"}[:cuts+1] {
				turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-" + version, Name: "write_file", Arguments: `{"path":"config/app.json","content":"` + version + ` broken version"}`}}})
				check := testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check-" + version, Name: "read_file", Arguments: `{"path":"missing-check"}`}}}
				if index == cuts {
					check.ToolCalls = append(check.ToolCalls, provider.ToolCall{ID: "blind-patch", Name: "write_file", Arguments: `{"path":"blind-patch.txt","content":"must not execute"}`})
				} else {
					deferPause := testutil.ErrorTurn(errors.New("transport interrupted after a failed check"))
					turns = append(turns, check, deferPause)
					continue
				}
				turns = append(turns, check)
			}
			for index := 0; index < cuts; index++ {
				diagnoses = append(diagnoses, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"structural","explanation":"The observed changes still fail the same check.","next_step":"Reconsider the owning component before another write."}`}}})
			}
			turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}}, testutil.Turn{Text: "prepared"})
			var dependencies host.Dependencies
			h, source, store, wg, og, _, critic := newRepairHost(t, turns, diagnoses, func(d *host.Dependencies) { dependencies = *d })
			first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
			if err != nil || first.RunStatus != work.RunBlocked || critic.CallCount() != 0 {
				t.Fatalf("first failure: %+v %v reviews=%d", first, err, critic.CallCount())
			}
			last := first
			for index := 0; index < cuts; index++ {
				h, err = host.New(dependencies)
				if err != nil {
					t.Fatal(err)
				}
				last, err = h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
				if err != nil || last.AttemptID != first.AttemptID || critic.CallCount() != index+1 {
					t.Fatalf("pause lost an adjacent failure: %+v %v reviews=%d want=%d", last, err, critic.CallCount(), index+1)
				}
			}
			if last.RunStatus != work.RunCompleted {
				t.Fatalf("diagnosed repair did not finish: %+v", last)
			}
			evidence, err := store.LoadAttemptEvidence(og, wg, first.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			sequences := map[int]bool{}
			for _, record := range evidence {
				if fact, ok := record.ExecutionFact(); ok {
					if fact.RepairCheckpoint != nil {
						sequence := fact.RepairCheckpoint.Sequence
						if sequences[sequence] {
							t.Fatal("pause reused a repair checkpoint sequence")
						}
						sequences[sequence] = true
					}
					if fact.FileChange != nil && strings.HasSuffix(fact.FileChange.Path, "blind-patch.txt") {
						t.Fatal("queued blind patch ran before diagnosis")
					}
				}
			}
			if len(sequences) != cuts+1 {
				t.Fatalf("lost failure checkpoints: %v", sequences)
			}
		})
	}
}

func TestChangingAcceptanceFailuresRequireReviewBeforeThirdVersion(t *testing.T) {
	var turns []testutil.Turn
	for _, content := range []string{"{", `{"name":"sample","retention_days":14,"export":{"enabled":false,"directory":"wrong"}}`, correctConfig} {
		turns = append(turns,
			testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(content) + `}`}}},
			testutil.Turn{Text: "candidate prepared"})
	}
	reviews := []testutil.Turn{{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_repair_diagnosis",
		Arguments: `{"scope":"local","explanation":"Parsing improved but the export goal remains unmet.","next_step":"Recheck the export values against the confirmed goal."}`}}}}
	h, source, store, wg, og, worker, critic := newRepairHost(t, turns, reviews)
	first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil || first.RunStatus != work.RunBlocked {
		t.Fatalf("first version: %+v %v", first, err)
	}
	request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
	second, err := h.HandleTurn(context.Background(), request)
	if err != nil || second.RunStatus != work.RunBlocked || critic.CallCount() != 0 {
		t.Fatalf("second version: %+v %v", second, err)
	}
	third, err := h.HandleTurn(context.Background(), request)
	if err != nil || third.RunStatus != work.RunCompleted || third.RunID != first.RunID || critic.CallCount() != 1 ||
		worker.CallCount() != 6 || !requestContains(worker.Requests()[4], "Recheck the export values") {
		t.Fatalf("changing failures bypassed review: %+v %v critic=%d worker=%d", third, err, critic.CallCount(), worker.CallCount())
	}
	records, err := store.LoadAttemptEvidence(og, wg, first.RunID, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if review, ok := record.RepairDiagnosis(); ok && review.Metrics.SameFailureCount == 1 && len(review.AttemptIDs) == 2 {
			return
		}
	}
	t.Fatal("changed-symptom diagnosis was not retained with the actual failure pair")
}

func TestLiveRepairReviewSurvivesExplicitContinuation(t *testing.T) {
	for _, mode := range []string{"provider-error", "cancel", "cancel-evidence", "changing-errors"} {
		t.Run(mode, func(t *testing.T) {
			turns := []testutil.Turn{
				{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"broken one"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "f1", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"config/app.json","content":"broken two"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "f2", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
				{Text: "prepared"},
			}
			answer := func(scope string) testutil.Turn {
				return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "diagnose", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"` + scope + `","explanation":"An unresolved prerequisite needs inspection.","next_step":"Retained diagnosis marker: inspect before changes."}`}}}
			}
			criticTurns := []testutil.Turn{answer(mode)}
			if mode == "provider-error" || mode == "changing-errors" {
				criticTurns = []testutil.Turn{testutil.ErrorTurn(errors.New("connection interrupted")), answer("structural")}
			}
			if mode == "changing-errors" {
				turns[3].ToolCalls[0].Arguments = `{"path":"another-missing-check"}`
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if mode == "cancel" || mode == "cancel-evidence" {
				criticTurns = []testutil.Turn{answer("structural")}
			}
			var dependencies host.Dependencies
			turnHost, source, store, wg, _, worker, critic := newRepairHost(t, turns, criticTurns, func(d *host.Dependencies) {
				if mode == "cancel" {
					d.Diagnoser = &cancelReviewOnce{delegate: d.Diagnoser, cancel: cancel}
				}
				if mode == "cancel-evidence" {
					d.IDs = &cancelCheckpointID{IDSource: d.IDs, cancel: cancel}
				}
				dependencies = *d
			})
			first, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "Enable export.", Workspace: source, Authority: runScope(source)})
			if err != nil || first.RunStatus != work.RunBlocked || worker.CallCount() != 4 {
				t.Fatalf("initial review: %+v %v", first, err)
			}
			reason := "independent repair review needs attention"
			if mode == "cancel" || mode == "cancel-evidence" {
				reason = "execution was stopped"
			} else if !strings.Contains(first.View.Summary, "原因还没查清") || !strings.Contains(first.View.RequiredNext, "继续当前任务") {
				t.Fatal("repair interruption lost the cause or continuation in the user view")
			}
			attempt, err := store.LoadAttempt(wg, first.RunID, 1)
			if err != nil || attempt.Status() != work.AttemptInterrupted || attempt.Failure() != "" || attempt.Interruption() != reason {
				t.Fatalf("review interruption: %+v %v", attempt, err)
			}
			blocked, err := store.LoadRun(wg, first.RunID)
			if err != nil || blocked.BlockReason() != reason {
				t.Fatalf("review block reason=%q %v", blocked.BlockReason(), err)
			}
			seen := make(map[string]bool)
			for _, id := range first.EvidenceIDs {
				if seen[id] {
					t.Fatalf("diagnostic receipt repeats persisted evidence %q", id)
				}
				seen[id] = true
			}
			turnHost, err = host.New(dependencies)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := turnHost.InspectRun(first.ConversationID, first.RunID)
			if err != nil || !reflect.DeepEqual(first.View, restored.View) {
				t.Fatalf("restart lost actual interruption: %+v %v", restored.View, err)
			}
			continued, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
			if err != nil {
				t.Fatal(err)
			}
			if (mode == "provider-error" || mode == "changing-errors") && critic.CallCount() != 2 {
				t.Fatal("unfinished diagnosis was bypassed")
			}
			if (mode == "cancel" || mode == "cancel-evidence") && critic.CallCount() != 1 {
				t.Fatal("cancelled diagnosis was bypassed")
			}
			if continued.RunID != first.RunID || worker.CallCount() != 6 || !requestContains(worker.Requests()[4], "Retained diagnosis marker") {
				t.Fatalf("continuation forgot diagnosis: %+v calls=%d", continued, worker.CallCount())
			}
		})
	}
}

func TestRepeatedLiveRepairsReceiveLatestDiagnosisWithoutAnAttemptCap(t *testing.T) {
	for _, mode := range []string{"same-turn", "resume", "review-outage"} {
		t.Run(mode, func(t *testing.T) {
			var turns []testutil.Turn
			for _, version := range []string{"one", "two", "three"} {
				turns = append(turns,
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "write-" + version, Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(version) + `}`}}},
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check-" + version, Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
				)
			}
			if mode == "resume" {
				turns = append(turns, testutil.ErrorTurn(errors.New("connection lost after diagnosis")))
			}
			turns = append(turns,
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
				testutil.Turn{Text: "prepared"},
			)
			diagnoses := []testutil.Turn{}
			for _, marker := range []string{"first review", "latest review"} {
				if mode == "review-outage" && marker == "latest review" {
					diagnoses = append(diagnoses, testutil.ErrorTurn(errors.New("second diagnosis unavailable")))
				}
				diagnoses = append(diagnoses, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: marker, Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"` + marker + `","next_step":"Reconsider using the latest observed changes."}`}}})
			}
			h, source, store, workGov, outcomeGov, worker, critic := newRepairHost(t, turns, diagnoses)
			first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
			if err != nil {
				t.Fatal(err)
			}
			last, repairRequest, reviews := first, 6, 2
			if mode == "resume" {
				repairRequest = 7
			}
			if mode == "review-outage" {
				reviews = 3
			}
			if mode != "same-turn" {
				if first.RunStatus != work.RunBlocked || worker.CallCount() != repairRequest {
					t.Fatalf("interruption = %+v, calls=%d", first, worker.CallCount())
				}
				last, err = h.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
			}
			if err != nil || last.RunID != first.RunID || last.RunStatus != work.RunCompleted || critic.CallCount() != reviews || worker.CallCount() != repairRequest+2 {
				t.Fatalf("repeated review = %+v %v critic=%d worker=%d", last, err, critic.CallCount(), worker.CallCount())
			}
			if !requestContains(worker.Requests()[repairRequest], "latest review") {
				t.Fatal("latest diagnosis did not reach the continuing worker")
			}
			secondReview := critic.Requests()[1].Messages[1].Content
			if !strings.Contains(secondReview, "first review") || !strings.Contains(secondReview, "checkpoint_sequence") || !strings.Contains(secondReview, "history") {
				t.Fatalf("live review forgot prior advice or later observations: %s", secondReview)
			}
			evidence, err := store.LoadAttemptEvidence(outcomeGov, workGov, first.RunID, 1)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, record := range evidence {
				if _, ok := record.RepairDiagnosis(); ok {
					count++
				}
			}
			if count != 2 {
				t.Fatalf("diagnosis history was overwritten: count=%d", count)
			}
		})
	}
}

type cancelCheckpointID struct {
	host.IDSource
	cancel   context.CancelFunc
	evidence int
}

func (s *cancelCheckpointID) Next(kind string) (string, error) {
	if kind == "evidence" {
		s.evidence++
		if s.evidence == 2 {
			s.cancel()
		}
	}
	return s.IDSource.Next(kind)
}

func TestHistoricalLiveReviewDoesNotReplaceNewFailureDiagnosis(t *testing.T) {
	turns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"one"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r1", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"config/app.json","content":"two"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r2", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "w3", Name: "write_file", Arguments: `{"path":"config/app.json","content":"new failure one"}`}}},
		{Text: "candidate prepared for verification"},
		{ToolCalls: []provider.ToolCall{{ID: "w4", Name: "write_file", Arguments: `{"path":"config/app.json","content":"new failure two"}`}}},
		{Text: "candidate prepared for verification"},
		{Text: "Still needs repair, not a completed result."},
	}
	criticTurns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "old", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"unknown","explanation":"Earlier failure unknown.","next_step":"Inspect before continuing."}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "new", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"semantic","explanation":"The newer failure contradicts the goal.","next_step":"Revise the goal."}`}}},
	}
	turnHost, source, _, _, _, worker, critic := newRepairHost(t, turns, criticTurns)
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	var last host.Receipt
	for i := 0; i < 2; i++ {
		last, err = turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID})
		if err != nil {
			t.Fatal(err)
		}
	}
	if critic.CallCount() != 2 || worker.CallCount() != 9 || last.AttemptID != "attempt-0003" || last.RunStatus != work.RunBlocked || !requestContains(worker.Requests()[8], "The newer failure contradicts the goal.") {
		t.Fatalf("older diagnosis suppressed new failures: %+v critic=%d worker=%d", last, critic.CallCount(), worker.CallCount())
	}
}

func TestNewerLiveReviewWinsOverHistoricalAttemptReview(t *testing.T) {
	turns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"config/app.json","content":"one"}`}}},
		{Text: "candidate prepared for verification"},
		{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"config/app.json","content":"two"}`}}},
		{Text: "candidate prepared for verification"},
		{ToolCalls: []provider.ToolCall{{ID: "w3", Name: "write_file", Arguments: `{"path":"config/app.json","content":"three"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r3", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "w4", Name: "write_file", Arguments: `{"path":"config/app.json","content":"four"}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "r4", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		testutil.ErrorTurn(errors.New("connection interrupted after latest diagnosis")),
		{ToolCalls: []provider.ToolCall{{ID: "repair", Name: "write_file", Arguments: `{"path":"config/app.json","content":` + quoted(correctConfig) + `}`}}},
		{Text: "prepared"},
	}
	criticTurns := []testutil.Turn{
		{ToolCalls: []provider.ToolCall{{ID: "old", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"local","explanation":"Earlier terminal failures need repair.","next_step":"Check the implementation."}`}}},
		{ToolCalls: []provider.ToolCall{{ID: "new", Name: "aip_submit_repair_diagnosis", Arguments: `{"scope":"semantic","explanation":"The latest observations contradict the goal.","next_step":"Correct the intended result."}`}}},
	}
	h, source, _, _, _, worker, critic := newRepairHost(t, turns, criticTurns)
	first, err := h.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Enable export", Workspace: source, Authority: runScope(source)})
	if err != nil {
		t.Fatal(err)
	}
	request := host.TurnRequest{ConversationID: first.ConversationID, ContinueRunID: first.RunID}
	for i := 0; i < 2; i++ {
		if _, err := h.HandleTurn(context.Background(), request); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		paused, err := h.InspectRun(first.ConversationID, first.RunID)
		if err != nil || paused.RunID != first.RunID || paused.AttemptID != "attempt-0003" || paused.RunStatus != work.RunBlocked || !strings.Contains(paused.Message, "The latest observations contradict the goal.") || paused.View.RequiredNext != "Correct the intended result." {
			t.Fatalf("latest live review was not retained: %+v, %v", paused, err)
		}
		inspected, err := h.InspectRun(first.ConversationID, first.RunID)
		if err != nil || !reflect.DeepEqual(paused.View, inspected.View) {
			t.Fatalf("inspection replaced the latest diagnosis with an older review: %+v %v", inspected, err)
		}
	}
	if worker.CallCount() != 9 || critic.CallCount() != 2 {
		t.Fatalf("replayed diagnosis or resumed obsolete goal: worker=%d critic=%d", worker.CallCount(), critic.CallCount())
	}
	continued, err := h.HandleTurn(context.Background(), request)
	if err != nil || continued.RunStatus != work.RunCompleted || continued.RunID != first.RunID || worker.CallCount() != 11 || critic.CallCount() != 2 || !requestContains(worker.Requests()[9], "The latest observations contradict the goal.") {
		t.Fatalf("latest review became a persistent veto: %+v %v worker=%d critic=%d", continued, err, worker.CallCount(), critic.CallCount())
	}
}

func TestRepairCoverageNoticeReachesHostSubscribers(t *testing.T) {
	turnHost, source, _, _, _, _, _ := newRepairHost(t, []testutil.Turn{{Text: "inspection done"}}, nil)
	if err := os.WriteFile(filepath.Join(source, "large.bin"), make([]byte, 2<<20), 0600); err != nil {
		t.Fatal(err)
	}
	events, unsubscribe, err := turnHost.SubscribeEvents(context.Background(), "coverage", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	if _, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{ConversationID: "coverage", UserInput: "Enable export", Workspace: source, Authority: runScope(source)}); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case item := <-events:
			if string(item.Kind) == "execution_notice" {
				return
			}
		default:
			t.Fatal("host dropped repair-observation coverage notice")
		}
	}
}

type cancelReviewOnce struct {
	delegate host.Diagnoser
	cancel   context.CancelFunc
}

func (d *cancelReviewOnce) Diagnose(ctx context.Context, request diagnosis.Request) (outcome.RepairDiagnosis, error) {
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
		return outcome.RepairDiagnosis{}, ctx.Err()
	}
	return d.delegate.Diagnose(ctx, request)
}
