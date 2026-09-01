package native

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

func TestCoordinatorWorkbenchProjectsOnlyPublicArtifacts(t *testing.T) {
	dir := t.TempDir()
	projectRoot := filepath.Join(dir, "project")
	writeWorkbenchFixture(t, dir, "l1-understanding.json", contract.L1UnderstandingPublication{
		Interpretation:           "我会创建一个可验证的本地工具。",
		Goal:                     "创建本地工具",
		ConfirmationRequired:     true,
		ConfirmationStatus:       "confirmed",
		UnresolvedValueQuestions: []string{"是否保留旧格式？"},
	})
	writeWorkbenchFixture(t, dir, "frozen-task.json", graph.FrozenTask{
		Goal:               "创建本地工具",
		ObservableOutcomes: []string{"生成可打开的输出文件"},
		NonGoals:           []string{"不联网"},
	})
	writeWorkbenchFixture(t, dir, "frozen-execution-contract.json", graph.ExecutionContract{
		Acceptance: []graph.AcceptanceItem{{
			ID: "output-opens", Requirement: "输出文件可以打开", Expected: "命令退出码为 0", Kind: "mechanical",
		}},
	})
	writeWorkbenchFixture(t, dir, "authority-envelope.json", contract.AuthorityEnvelope{
		ProjectRoot: projectRoot,
		ReadRoots:   []string{projectRoot},
		WriteRoots:  []string{filepath.Join(projectRoot, "output")},
		CreateRoots: []string{filepath.Join(projectRoot, "output")},
		Permissions: []string{"project-read", "project-write"},
		RiskBounds:  []string{"no-network"},
	})
	writeWorkbenchFixture(t, dir, "method-plan.json", graph.MethodPlan{
		Reason:       "任务需要先验证输出格式。",
		WorkPackages: []graph.WorkPackage{{ID: "inspect", Goal: "检查本地输入格式"}, {ID: "implement", Goal: "实现并运行本地验证"}},
	})
	writeWorkbenchFixture(t, dir, "harness.json", aipruntime.AttemptEvidencePublication{
		Attempt:        1,
		ChangedPaths:   []string{filepath.Join(projectRoot, "output", "tool.py")},
		ScopeValid:     true,
		TechnicalPass:  true,
		CheckerVerdict: "pass",
		Commands: []aipruntime.PublicCommandResult{{
			ID: "verify-output", ExitCode: 0, Stdout: "opened output", Stderr: "warning retained separately",
		}},
	})
	writeWorkbenchFixture(t, dir, "l1-delivery-report.json", graph.L1DeliveryReport{
		Summary: "已创建本地工具并完成验证。",
		Claims: []graph.DeliveryClaim{
			{Statement: "输出文件已通过机械验证", Status: graph.ClaimVerified},
			{Statement: "跨平台行为尚未验证", Status: graph.ClaimUnknown},
		},
		Risks:       []string{"不同系统需要再次验证"},
		Rollback:    "删除本次创建的输出目录。",
		EvidenceIDs: []string{"evidence-command-01"},
	})
	writeWorkbenchFixture(t, dir, "private-transcript.json", map[string]string{"secret": "never expose this"})

	coordinator := &Coordinator{
		status: contract.AIPRunStatus{
			RunID: "run-safe", State: contract.StateVerifying,
			Budget: contract.BudgetStatus{Calls: 3, MaxCalls: 24, Spent: contract.Money{Amount: 0.12, Currency: "CNY"}, CostKnown: true},
		},
		workbenchDir: dir,
	}
	view := coordinator.Workbench()
	if !view.Available || view.Status.RunID != "run-safe" || view.Status.Attempt != 1 {
		t.Fatalf("workbench status = %#v", view.Status)
	}
	if !view.Understanding.Available || view.Understanding.ConfirmationStatus != "confirmed" {
		t.Fatalf("workbench understanding = %#v", view.Understanding)
	}
	if !view.Task.Available || view.Task.Goal != "创建本地工具" || len(view.Acceptance) != 1 {
		t.Fatalf("workbench task = %#v acceptance=%#v", view.Task, view.Acceptance)
	}
	if !view.Boundary.Available || view.Boundary.ReadRoots != 1 || len(view.Boundary.Permissions) != 2 {
		t.Fatalf("workbench boundary = %#v", view.Boundary)
	}
	if view.Plan == nil || len(view.Plan.Steps) != 2 {
		t.Fatalf("workbench plan = %#v", view.Plan)
	}
	if !view.Delivery.Available || len(view.Delivery.Completed) != 1 || len(view.Delivery.Unknown) != 1 {
		t.Fatalf("workbench delivery = %#v", view.Delivery)
	}

	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, forbidden := range []string{"never expose this", projectRoot, "private-transcript.json"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("workbench leaked %q: %s", forbidden, text)
		}
	}
	if !strings.Contains(text, "stdout: opened output") || !strings.Contains(text, "stderr: warning retained separately") {
		t.Fatalf("workbench lost independent public command streams: %s", text)
	}
}

func TestCoordinatorWorkbenchDoesNotReadUnlistedArtifacts(t *testing.T) {
	dir := t.TempDir()
	writeWorkbenchFixture(t, dir, "private-transcript.json", map[string]string{"secret": "do not surface"})
	var target map[string]string
	if readWorkbenchArtifact(dir, "private-transcript.json", &target) {
		t.Fatal("unlisted private artifact was readable through workbench")
	}

	view := (&Coordinator{status: contract.AIPRunStatus{RunID: "run-empty"}, workbenchDir: dir}).Workbench()
	if !view.Available {
		t.Fatal("active run without optional artifacts should still be visible")
	}
	if view.Understanding.Available || view.Task.Available || view.Boundary.Available || view.Plan != nil || view.Delivery.Available || len(view.Evidence) != 0 {
		t.Fatalf("missing public artifacts produced invented workbench data: %#v", view)
	}
}

func writeWorkbenchFixture(t *testing.T, dir, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
