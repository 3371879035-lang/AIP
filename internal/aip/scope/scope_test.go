package scope

import (
	"errors"
	"testing"

	"reasonix/internal/aip/contract"
)

func fixture() TrustedContract {
	return TrustedContract{
		ProjectRoot:    "C:/workspace/project",
		SnapshotSHA256: "snapshot",
		ReadPaths:      []string{"src/a.go", "src/a_test.go"},
		WritePaths:     []string{"src/a.go"},
		CreatePaths:    []string{"src/new_test.go"},
		Commands:       []TrustedCommand{{ID: "test", Command: "go test ./..."}},
		ProtectedPaths: []string{".git", ".env"},
	}
}

func TestProposeCannotExpandTrustedPathsOrCommands(t *testing.T) {
	_, err := Propose(fixture(), Candidate{WritePaths: []string{"src/other.go"}})
	if !errors.Is(err, ErrScopeExpansionRequired) {
		t.Fatalf("error = %v, want scope expansion", err)
	}
	_, err = Propose(fixture(), Candidate{WritePaths: []string{"src/a.go"}, CommandIDs: []string{"publish"}})
	if !errors.Is(err, ErrScopeExpansionRequired) {
		t.Fatalf("error = %v, want command scope expansion", err)
	}
}

func TestProposeAndApprovalBindSnapshotAndHash(t *testing.T) {
	p, err := Propose(fixture(), Candidate{ID: "scope-1", WritePaths: []string{"src/a.go"}, CommandIDs: []string{"test"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Risk != contract.ScopeLow {
		t.Fatalf("risk = %q, want low", p.Risk)
	}
	a, err := Approve(p, "user", "nonce")
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateApproval(p, a, "snapshot"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateApproval(p, a, "changed"); err == nil {
		t.Fatal("stale approval unexpectedly validated")
	}
}

func TestHighRiskIsBlocked(t *testing.T) {
	trusted := fixture()
	trusted.WritePaths = append(trusted.WritePaths, "package.json")
	p, err := Propose(trusted, Candidate{WritePaths: []string{"package.json"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Risk != contract.ScopeHigh || len(p.BlockedReasons) == 0 {
		t.Fatalf("proposal = %+v, want blocked high risk", p)
	}
	if _, err := Approve(p, "user", "nonce"); err == nil {
		t.Fatal("high-risk proposal was approved")
	}
}

func TestClassifyRouteSeparatesProgrammingAmbiguityAndChat(t *testing.T) {
	tests := []struct {
		request string
		want    RouteKind
	}{
		{"Please fix the bug in src/a.go", RouteProgramming},
		{"给页面加登录按钮", RouteProgramming},
		{"这个函数报错了，帮我处理", RouteProgramming},
		{"优化保存速度", RouteProgramming},
		{"把登录按钮改成红色", RouteProgramming},
		{"登录按钮改成红色", RouteProgramming},
		{"Update normalize_label so labels are lowercase and hyphen-separated.", RouteProgramming},
		{"Build me a standard-library-only helper in file_advisor.py. It must return deterministic advice and must never scan, move, or delete files.", RouteProgramming},
		{"帮我做一个电脑文件管理的东西", RouteAmbiguousProgramming},
		{"给网约车司机做一个乘客助手", RouteAmbiguousProgramming},
		{"做一个电商客服系统", RouteAmbiguousProgramming},
		{"这里性能不对，帮我看看。", RouteExplore},
		{"我想验证记忆调用 MoE 是否可行，但具体结构还没想好。", RouteExplore},
		{"我想设计一个强化反馈学习的实验。", RouteExplore},
		{"我有一个长程决策研究构想，目前只是方向。", RouteExplore},
		{"这是项目习惯：交付先给完成内容，技术细节放后面，别连续问很多问题。", RouteChat},
		{"Build me a personal file organizer", RouteAmbiguousProgramming},
		{"Build me a file helper", RouteAmbiguousProgramming},
		{"Build me a file helper and explain the important choices because I have no programming experience", RouteAmbiguousProgramming},
		{"use a task subagent to write a file", RouteChat},
		{"delegate this to a sub-agent and update the file", RouteChat},
		{"Fix the subagent implementation in internal/agent", RouteProgramming},
		{"Help me understand this paragraph", RouteChat},
		{"帮我搭建一个校园二手交易平台", RouteAmbiguousProgramming},
		{"Explain why this code uses a mutex", RouteChat},
		{"解释这段代码为什么使用互斥锁", RouteChat},
		{"为什么登录按钮改成了红色", RouteChat},
		{"今天天气怎么样", RouteChat},
	}
	for _, test := range tests {
		t.Run(test.request, func(t *testing.T) {
			if got := ClassifyRoute(test.request); got.Kind != test.want {
				t.Fatalf("ClassifyRoute(%q) = %+v, want %s", test.request, got, test.want)
			}
		})
	}
}

func TestClassifyRouteUsesUserFacingTaskModes(t *testing.T) {
	if got := ClassifyRoute("修复 src/retry.go 中的退避计算"); got.Kind != RouteExecute {
		t.Fatalf("execute route = %+v", got)
	}
	if got := ClassifyRoute("我想做一个记忆调用 MoE 实验，先看看是否可行"); got.Kind != RouteExplore {
		t.Fatalf("explore route = %+v", got)
	}
	if got := ClassifyRoute("解释这段重试代码"); got.Kind != RouteChat {
		t.Fatalf("chat route = %+v", got)
	}
}

func TestIsCodeActionKeepsCompatibilityWithBothProgrammingRoutes(t *testing.T) {
	if !IsCodeAction("修复这个项目里的代码问题") || !IsCodeAction("帮我做一个文件管理助手") {
		t.Fatal("programming route was not classified")
	}
	if IsCodeAction("解释这段代码") || IsCodeAction("今天天气怎么样") {
		t.Fatal("ordinary chat entered AIP")
	}
}
