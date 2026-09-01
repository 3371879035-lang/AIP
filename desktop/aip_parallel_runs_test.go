package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"reasonix/internal/agent"
	"reasonix/internal/aip/contract"
	"reasonix/internal/control"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type gatedAIPTurnHost struct {
	label   string
	entered chan<- string
	release <-chan struct{}
}

func (h *gatedAIPTurnHost) HandleTurn(ctx context.Context, request control.AIPTurnRequest) (control.TurnReceipt, error) {
	select {
	case h.entered <- h.label:
	case <-ctx.Done():
		return control.TurnReceipt{}, ctx.Err()
	}
	select {
	case <-h.release:
	case <-ctx.Done():
		return control.TurnReceipt{}, ctx.Err()
	}
	if request.RunConversation == nil {
		return control.TurnReceipt{}, fmt.Errorf("conversation runtime is unavailable")
	}
	if err := request.RunConversation(ctx); err != nil {
		return control.TurnReceipt{}, err
	}
	return control.TurnReceipt{
		TurnID:      request.TurnID,
		Disposition: control.TurnDispositionChat,
	}, nil
}

func (*gatedAIPTurnHost) Status() contract.AIPRunStatus { return contract.AIPRunStatus{} }

func TestDesktopIndependentTabsEnterIndependentAIPHostsConcurrently(t *testing.T) {
	isolateDesktopUserDirs(t)
	entered := make(chan string, 2)
	release := make(chan struct{})
	dir := t.TempDir()
	tabs := make(map[string]*WorkspaceTab, 2)
	controllers := make([]*control.Controller, 0, 2)

	for _, id := range []string{"run-a", "run-b"} {
		provider := &capturingProvider{}
		executor := agent.New(provider, tool.NewRegistry(), agent.NewSession("AIP test host"), agent.Options{}, event.Discard)
		controller := control.New(control.Options{
			Runner:        executor,
			Executor:      executor,
			AIPHost:       &gatedAIPTurnHost{label: id, entered: entered, release: release},
			AIPRole:       control.AIPRoleUser,
			SystemPrompt:  "AIP test host",
			SessionDir:    dir,
			SessionPath:   filepath.Join(dir, id+".jsonl"),
			Label:         id,
			WorkspaceRoot: filepath.Join(dir, id),
			Sink:          event.Discard,
		})
		controllers = append(controllers, controller)
		tabs[id] = &WorkspaceTab{
			ID:            id,
			Ctrl:          controller,
			Scope:         "project",
			WorkspaceRoot: filepath.Join(dir, id),
			SessionPath:   filepath.Join(dir, id+".jsonl"),
			Ready:         true,
			disabledMCP:   map[string]ServerView{},
		}
	}
	defer func() {
		for _, controller := range controllers {
			controller.Close()
		}
	}()

	app := &App{
		tabs:        tabs,
		tabOrder:    []string{"run-a", "run-b"},
		activeTabID: "run-a",
	}
	if err := app.SubmitToTab("run-a", "first independent run"); err != nil {
		t.Fatalf("SubmitToTab(run-a): %v", err)
	}
	if err := app.SubmitToTab("run-b", "second independent run"); err != nil {
		t.Fatalf("SubmitToTab(run-b): %v", err)
	}

	seen := map[string]bool{}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(seen) < 2 {
		select {
		case id := <-entered:
			seen[id] = true
		case <-deadline.C:
			t.Fatalf("only these AIP hosts entered before release: %v", seen)
		}
	}
	close(release)

	for _, controller := range controllers {
		waitDesktopControllerIdle(t, controller)
	}
}

func waitDesktopControllerIdle(t *testing.T, controller *control.Controller) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !controller.RuntimeStatus().Running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("AIP controller did not become idle")
}
