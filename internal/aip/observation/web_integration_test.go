package observation

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/semantic"
)

func TestWebObserverRealCLI(t *testing.T) {
	cli := os.Getenv("AIP_PLAYWRIGHT_CLI")
	if cli == "" {
		t.Skip("set AIP_PLAYWRIGHT_CLI to run the pinned Playwright CLI integration")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	root := filepath.Join("testdata", "web-login")
	root, err = filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(t.TempDir(), "evidence")
	request := Request{
		WorkspaceRoot: root,
		ArtifactsDir:  artifacts,
		Plan:          semantic.ObservationPlan{ID: "web-login", Target: semantic.TargetWeb, StartCommandID: "serve-login", CaseIDs: []string{"success"}},
		Cases: []semantic.InteractionCase{{
			ID: "success", PlanID: "web-login", RequirementIDs: []string{"login"}, BehaviorIDs: []string{"valid-login"},
			Actions: []semantic.InteractionAction{
				{ID: "open", Kind: semantic.ActionNavigate, Path: "/login"},
				{ID: "username", Kind: semantic.ActionFill, Selector: semantic.InteractionSelector{Role: "textbox", Name: "Username"}, Value: "student"},
				{ID: "password", Kind: semantic.ActionFill, Selector: semantic.InteractionSelector{Role: "textbox", Name: "Password"}, Value: "safe-pass"},
				{ID: "submit", Kind: semantic.ActionClick, Selector: semantic.InteractionSelector{Role: "button", Name: "Sign in"}},
			},
			Assertions: []semantic.InteractionAssertion{{ID: "welcome", Kind: semantic.AssertionContains, Selector: semantic.InteractionSelector{Role: "alert"}, Property: "text", Expected: "Welcome, student"}},
		}},
		Start: StartSpec{CommandID: "serve-login", Executable: "node", Args: []string{"server.mjs"}, Env: map[string]string{"PORT": strconv.Itoa(port)}, BaseURL: "http://127.0.0.1:" + strconv.Itoa(port), ReadyTimeoutMillis: 10000},
	}
	observer := NewWebObserver(WebOptions{Tool: ToolSpec{Executable: cli, Version: PlaywrightCLIVersion}})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	receipt := Run(ctx, observer, request)
	if !receipt.Passed {
		t.Fatalf("real web receipt = %+v", receipt)
	}
	if !strings.Contains(receipt.Console, "login accepted") || !strings.Contains(receipt.Network, "/api/session") {
		t.Fatalf("runtime evidence missing: console=%q network=%q", receipt.Console, receipt.Network)
	}
	if len(receipt.Artifacts) < 3 {
		t.Fatalf("expected snapshot, screenshot and trace evidence, got %+v", receipt.Artifacts)
	}
}
