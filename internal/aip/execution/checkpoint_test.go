package execution_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/event"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func TestReviewObservesFailedChangedVersionsInsideOneLoop(t *testing.T) {
	for _, fixture := range []string{"small", "large-asset", "near-total-budget"} {
		t.Run(fixture, func(t *testing.T) { testReviewObservedVersions(t, fixture) })
	}
}

func testReviewObservedVersions(t *testing.T, fixture string) {
	t.Helper()
	request, _ := newRequest(t)
	write := func(name string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(request.Workspace, name), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if fixture == "large-asset" {
		write("00-large.bin", 2<<20)
	}
	if fixture == "near-total-budget" {
		for i := 0; i < 15; i++ {
			write(fmt.Sprintf("00-%02d.bin", i), 1<<20)
		}
		write("01-most-remaining.bin", (1<<20)-32)
		write("02-does-not-fit.bin", 64)
	}
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"result.txt","content":"first"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check1", Name: "read_file", Arguments: `{"path":"missing-check.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"result.txt","content":"second"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "check2", Name: "read_file", Arguments: `{"path":"missing-check.txt"}`}}},
		testutil.Turn{Text: "paused"},
	)
	var observations []execution.RepairCheckpoint
	request.Review = func(_ context.Context, checkpoint execution.RepairCheckpoint) (string, error) {
		observations = append(observations, checkpoint)
		return "Review the actual architecture before another edit.", nil
	}
	engine, err := execution.NewEngine(model)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if len(observations) != 2 {
		t.Fatalf("observed changed failure checkpoints = %d, want 2", len(observations))
	}
	for i, checkpoint := range observations {
		var diff string
		for _, change := range checkpoint.Changes {
			diff += change.Change
		}
		if diff == "" || (i == 1 && (!strings.Contains(diff, "first") || !strings.Contains(diff, "second"))) {
			t.Fatalf("checkpoint %d has no actual diff: %s", i, diff)
		}
	}
}

func TestRepairObservationIncludesShellEdits(t *testing.T) {
	request, _ := newRequestWithCapabilities(t, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess)
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "shell-write", Name: "bash", Arguments: `{"command":"echo changed > result.txt"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "failure", Name: "read_file", Arguments: `{"path":"missing-check"}`}}},
		testutil.Turn{Text: "observed"},
	)
	var changes int
	request.Review = func(_ context.Context, checkpoint execution.RepairCheckpoint) (string, error) {
		for _, change := range checkpoint.Changes {
			if strings.Contains(change.Change, "changed") {
				changes++
			}
		}
		return "", nil
	}
	engine, _ := execution.NewEngine(model)
	result, err := engine.Execute(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("shell changes were not observed: %+v", result.Facts)
	}
}

func TestRepairObservationRecoversWithoutInventingChanges(t *testing.T) {
	for _, mode := range []string{"directory", "oversized"} {
		t.Run(mode, func(t *testing.T) {
			request, _ := newRequest(t)
			path := filepath.Join(request.Workspace, "changing.txt")
			write := func(data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write([]byte("initial"))
			notices, reviews := 0, 0
			request.Sink = event.FuncSink(func(item event.Event) {
				if item.Kind == event.Notice && item.Code == execution.NoticeRepairCoverage {
					notices++
				}
				if item.Kind != event.ToolResult {
					return
				}
				switch item.Tool.ID {
				case "gap", "gap-again":
					if item.Tool.ID == "gap-again" {
						return
					}
					if mode == "directory" {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
						if err := os.Mkdir(path, 0700); err != nil {
							t.Fatal(err)
						}
					} else {
						write(make([]byte, 2<<20))
					}
				case "restored":
					if mode == "directory" {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
					}
					write([]byte("restored baseline"))
				case "changed":
					write([]byte("observed correction"))
				}
			})
			request.Review = func(_ context.Context, checkpoint execution.RepairCheckpoint) (string, error) {
				reviews++
				if len(checkpoint.Changes) != 1 ||
					!strings.Contains(checkpoint.Changes[0].Change, "restored baseline") ||
					!strings.Contains(checkpoint.Changes[0].Change, "observed correction") {
					t.Fatalf("invented a change across an observation gap: %+v", checkpoint)
				}
				return "", nil
			}
			var turns []testutil.Turn
			for _, id := range []string{"gap", "gap-again", "restored", "changed"} {
				turns = append(turns, testutil.Turn{ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: `{"path":"missing"}`}}})
			}
			turns = append(turns, testutil.Turn{Text: "stopped"})
			engine, _ := execution.NewEngine(testutil.NewMock("worker", turns...))
			if _, err := engine.Execute(context.Background(), request); err != nil {
				t.Fatal(err)
			}
			if reviews != 1 {
				t.Fatalf("reviews=%d, want 1", reviews)
			}
			if mode == "oversized" && notices != 1 {
				t.Fatalf("notices=%d, want 1", notices)
			}
		})
	}
}

func TestRepairObservationLimitsDoNotBlockTools(t *testing.T) {
	request, _ := newRequest(t)
	if err := os.WriteFile(filepath.Join(request.Workspace, "large.bin"), make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	request.Review = func(context.Context, execution.RepairCheckpoint) (string, error) {
		t.Fatal("claimed complete observation")
		return "", nil
	}
	notices := 0
	request.Sink = event.FuncSink(func(item event.Event) {
		if item.Kind == event.Notice {
			notices++
		}
	})
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{
			{ID: "write", Name: "write_file", Arguments: `{"path":"result.txt","content":"done"}`},
			{ID: "write-second", Name: "write_file", Arguments: `{"path":"second.txt","content":"also done"}`},
		}},
		testutil.Turn{Text: "done"},
	)
	engine, _ := execution.NewEngine(model)
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(request.Workspace, "result.txt")); err != nil || string(data) != "done" {
		t.Fatalf("observation limit became write policy: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(request.Workspace, "second.txt")); err != nil || string(data) != "also done" {
		t.Fatalf("coverage warning cancelled a queued action: %q %v", data, err)
	}
	if notices != 1 {
		t.Fatalf("coverage notices = %d, want one", notices)
	}
}

func TestRepairObservationHonorsReadDenyAndAsk(t *testing.T) {
	for _, ask := range []bool{false, true} {
		t.Run(fmt.Sprint(ask), func(t *testing.T) {
			policy := permission.Policy{Mode: permission.Allow}
			rules := []permission.Rule{{Tool: "read_file", Subject: "*"}}
			if ask {
				policy.Ask = rules
			} else {
				policy.Deny = rules
			}
			request, _ := newRequestWithPolicy(t, &policy)
			if err := os.WriteFile(filepath.Join(request.Workspace, "private.txt"), []byte("private-old-value"), 0600); err != nil {
				t.Fatal(err)
			}
			request.Review = func(_ context.Context, checkpoint execution.RepairCheckpoint) (string, error) {
				t.Fatalf("diagnosis read a denied/unapproved file: %+v", checkpoint)
				return "", nil
			}
			model := testutil.NewMock("worker",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "overwrite", Name: "write_file", Arguments: `{"path":"private.txt","content":"new"}`}}},
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: `{"path":"missing"}`}}},
				testutil.Turn{Text: "stopped"},
			)
			engine, _ := execution.NewEngine(model)
			if _, err := engine.Execute(context.Background(), request); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRepeatedReadErrorsWithoutChangesDoNotRequestRepair(t *testing.T) {
	request, _ := newRequest(t)
	request.Review = func(context.Context, execution.RepairCheckpoint) (string, error) {
		t.Fatal("read errors were counted as failed changes")
		return "", nil
	}
	model := testutil.NewMock("worker",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "r1", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "r2", Name: "read_file", Arguments: `{"path":"missing"}`}}},
		testutil.Turn{Text: "no file"},
	)
	engine, _ := execution.NewEngine(model)
	if _, err := engine.Execute(context.Background(), request); err != nil {
		t.Fatal(err)
	}
}
