package diagnosis_test

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/diagnosis"
	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestHistoryKeepsReviewHypothesesSeparateFromObservedFacts(t *testing.T) {
	wg, og := work.NewGovernor(), outcome.NewGovernor()
	now := time.Unix(100, 0).UTC()
	newTask := func(goal string) (work.TaskContractRevision, work.RunRecord, work.AttemptRecord) {
		t.Helper()
		contract, err := wg.NewTaskContractRevision("run-1", 1, work.ContractDraft{
			Goal: goal, ObservableResults: []string{"the application starts"},
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		run, err := wg.NewRun(work.NewRunParams{ID: "run-1", ContractRevision: contract,
			AuthorityGrantID: "authority-1", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		attempt, err := wg.NewAttempt(run, 1, now)
		if err != nil {
			t.Fatal(err)
		}
		return contract, run, attempt
	}
	contract, run, attempt := newTask("repair the application")
	var checkpoints []outcome.EvidenceRecord
	for i, version := range []string{"first", "second", "third"} {
		record, err := og.RecordExecutionFact("checkpoint-"+version, contract, run, attempt,
			execution.Fact{Kind: execution.FactRepairCheckpoint, RepairCheckpoint: &execution.RepairCheckpoint{
				Sequence: i + 1, Changes: []execution.FileChange{{Path: "app", Change: "+ " + version}},
				Failure: execution.ToolResult{ToolName: "check", Error: "incompatible interface", Output: "public failure " + version},
			}})
		if err != nil {
			t.Fatal(err)
		}
		checkpoints = append(checkpoints, record)
	}
	first, err := diagnosis.NewCheckpointRequest(contract, run, attempt, checkpoints[:1], checkpoints[1:2])
	if err != nil {
		t.Fatal(err)
	}
	answer := func(scope, explanation, nextStep string) testutil.Turn {
		data, err := json.Marshal(map[string]string{"scope": scope, "explanation": explanation, "next_step": nextStep})
		if err != nil {
			t.Fatal(err)
		}
		return testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "review", Name: "aip_submit_repair_diagnosis", Arguments: string(data)}}}
	}
	model := testutil.NewMock("review", answer("local", "A local correction may suffice.", "Check the interface before adding another wrapper."))
	diagnoser, _ := diagnosis.NewProviderDiagnoser(model)
	result, err := diagnoser.Diagnose(context.Background(), first)
	if err != nil {
		t.Fatal(err)
	}
	review, err := og.RecordRepairDiagnosis("prior-review", contract, run, attempt, result)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := og.RecordExecutionFact("worker-story", contract, run, attempt, execution.NewWorkerMessageFact("my architecture was definitely right"))
	if err != nil {
		t.Fatal(err)
	}
	foreignContract, foreignRun, foreignAttempt := newTask("UNRELATED GOAL")
	foreign, err := og.RecordExecutionFact("unrelated-fact", foreignContract, foreignRun, foreignAttempt,
		execution.NewFileChangeFact("unrelated", "UNRELATED PRIVATE CONTENT"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := diagnosis.NewCheckpointRequest(contract, run, attempt, checkpoints[1:2], checkpoints[2:])
	if err != nil {
		t.Fatal(err)
	}
	withHistory, err := current.WithHistory([]diagnosis.AttemptFacts{
		{Attempt: attempt, Evidence: []outcome.EvidenceRecord{checkpoints[2], review, worker, checkpoints[0], foreign, checkpoints[1]}},
		{Attempt: foreignAttempt, Evidence: []outcome.EvidenceRecord{foreign}},
	})
	if err != nil {
		t.Fatal(err)
	}
	nextAnswer := answer("structural", "Reconsider the interface ownership.", "Replace the redundant wrapper if confirmed by inspection.")
	nextModel := testutil.NewMock("review", nextAnswer, nextAnswer)
	next, _ := diagnosis.NewProviderDiagnoser(nextModel)
	without, err := next.Diagnose(context.Background(), current)
	if err != nil {
		t.Fatal(err)
	}
	with, err := next.Diagnose(context.Background(), withHistory)
	if err != nil || !reflect.DeepEqual(with, without) || current.ValidateResult(with) != nil {
		t.Fatalf("history altered current AIP facts: %+v %+v %v", without, with, err)
	}
	input := nextModel.Requests()[1].Messages[1].Content
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &payload); err != nil {
		t.Fatal(err)
	}
	var history map[string]json.RawMessage
	if err := json.Unmarshal(payload["history"], &history); err != nil {
		t.Fatal(err)
	}
	var observations []map[string]any
	if err := json.Unmarshal(history["observations"], &observations); err != nil {
		t.Fatal(err)
	}
	if len(observations) != 1 || observations[0]["checkpoint_sequence"] != float64(1) ||
		!strings.Contains(string(history["reviews"]), "A local correction may suffice.") ||
		!strings.Contains(string(payload["failed_observations"]), "public failure third") {
		t.Fatalf("history lost the hypothesis/observation links: %s", input)
	}
	if strings.Contains(input, "definitely right") || strings.Contains(input, "UNRELATED") {
		t.Fatalf("history imported worker rationale or another goal: %s", input)
	}
}
