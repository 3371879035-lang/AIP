package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"reasonix/internal/agent/testutil"
	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/model"
)

func TestConfiguredComposeStreamsIntoAIPWithoutController(t *testing.T) {
	requests := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read request", http.StatusBadRequest)
			return
		}
		requests <- r.URL.Path + "\n" + r.Header.Get("Authorization") + "\n" + string(data)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"answer\",\"type\":\"function\",\"function\":{\"name\":\"aip_submit_turn\",\"arguments\":\"{\\\"disposition\\\":\\\"chat\\\",\\\"message\\\":\\\"hello from configured model\\\"}\"}}]}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "aip.toml")
	content := fmt.Sprintf("default_model = 'local/example'\n[[providers]]\nname = 'local'\nkind = 'openai'\nbase_url = '%s/v1'\nmodel = 'example'\napi_key_env = 'AIP_COMPOSE_TEST_KEY'\n[agent]\nsystem_prompt = 'LEGACY_PROMPT_MUST_NOT_RUN'\n", server.URL)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIP_COMPOSE_TEST_KEY", "test-only-key")
	turnHost, err := aipapp.Compose(context.Background(), aipapp.Options{
		Models: &model.Options{ConfigPath: path}, Harness: composeHarness{},
		StateRoot: t.TempDir(), CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 0 {
		t.Fatal("composition must not make model requests")
	}
	receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Hello."})
	if err != nil || receipt.Disposition != interaction.Chat || receipt.Message != "hello from configured model" || receipt.RunID != "" {
		t.Fatalf("receipt = %+v, %v", receipt, err)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d", len(requests))
	}
	received := <-requests
	if !strings.Contains(received, "Bearer test-only-key\n") {
		t.Fatal("explicit environment credential was not used")
	}
	if !strings.Contains(received, "/chat/completions\n") || !strings.Contains(received, "aip_submit_turn") || strings.Contains(received, "LEGACY_PROMPT_MUST_NOT_RUN") {
		t.Fatalf("wrong composition request: %s", received)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != content {
		t.Fatalf("configuration rewritten: %v", err)
	}
}

func TestConfiguredComposeRejectsAmbiguousProviderSources(t *testing.T) {
	root := t.TempDir()
	_, err := aipapp.Compose(context.Background(), aipapp.Options{
		Models: &model.Options{ConfigPath: "unused"}, InteractionProvider: testutil.NewMock("unused"),
		Harness: composeHarness{}, StateRoot: root, CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err == nil {
		t.Fatal("accepted mixed provider sources")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid composition created state: %v", err)
	}
}

func TestConfiguredComposeRejectsInvalidConfigBeforeStateCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aip.toml")
	if err := os.WriteFile(path, []byte("default_model = 'not-configured'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_, err := aipapp.Compose(context.Background(), aipapp.Options{
		Models: &model.Options{ConfigPath: path}, Harness: composeHarness{},
		StateRoot: root, CandidateRoot: t.TempDir(), Clock: composeClock{}, IDs: composeIDs{},
	})
	if err == nil {
		t.Fatal("invalid configuration accepted")
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid model created state: %v", err)
	}
}

func TestConfiguredCompositionHasNoLegacyControllerDependency(t *testing.T) {
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	command := exec.Command(filepath.Join(runtime.GOROOT(), "bin", goName), "list", "-deps", ".")
	data, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("inspect dependency graph: %v\n%s", err, data)
	}
	for _, dependency := range strings.Fields(string(data)) {
		switch dependency {
		case "reasonix/internal/boot", "reasonix/internal/control", "reasonix/internal/recovery":
			t.Fatalf("AIP composition imports legacy product owner: %s", dependency)
		}
	}
}
