//go:build windows

package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/app"
	"reasonix/internal/aip/artifact"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution/native"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/work"
	"reasonix/internal/plugin"
	"reasonix/internal/provider"
	"reasonix/internal/sandbox"
	"reasonix/internal/tool"
	"reasonix/internal/tool/builtin"
)

func nativeFixture(t *testing.T) (native.Config, string) {
	t.Helper()
	path := os.Getenv("AIP_NATIVE_TEST_CONFIG")
	if path == "" {
		t.Skip("dedicated-account controlled fixture is opt-in")
	}
	cfg, err := native.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if worker := os.Getenv("AIP_NATIVE_TEST_WORKER"); worker != "" {
		cfg.Executable = worker
	}
	root := filepath.Dir(filepath.Dir(path))
	return cfg, root
}

func TestNativeAccountPrivateStateBoundary(t *testing.T) {
	cfg, fixture := nativeFixture(t)
	privateDisclosureAudit(t, &app.Options{ToolBoundary: cfg}, func(t *testing.T) string {
		root, err := os.MkdirTemp(filepath.Join(fixture, "private"), "state-")
		if err != nil {
			t.Fatal(err)
		}
		return root
	})
}

func TestNativeAccountConfiguredProductBoundary(t *testing.T) {
	_, fixture := nativeFixture(t)
	seed, err := os.ReadFile(os.Getenv("AIP_NATIVE_TEST_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	privateDisclosureAudit(t, nil, func(t *testing.T) string {
		root, err := os.MkdirTemp(filepath.Join(fixture, "private"), "configured-")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "execution-identity.json"), seed, 0600); err != nil {
			t.Fatal(err)
		}
		return root
	})
}

func TestNativeAccountHostOnlyDocumentsThroughConfiguredApp(t *testing.T) {
	cfg, fixture := nativeFixture(t)
	inputDir := filepath.Join(fixture, "host-inputs")
	word := filepath.Join(inputDir, "requirements.docx")
	writeInteractionDOCX(t, word, "HOST-DOCUMENT-REQUIREMENT")
	pdf := filepath.Join(inputDir, "reference.pdf")
	writeTextPDF(t, pdf, "HOST-DOCUMENT-REQUIREMENT")
	imagePath := filepath.Join(inputDir, "diagram.png")
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imagePath, picture.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile(os.Getenv("AIP_NATIVE_TEST_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{word, pdf, imagePath} {
		t.Run(filepath.Ext(path), func(t *testing.T) {
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			// Establish that this fixture really reproduces an ordinary Host-only
			// document, rather than granting the worker access to make it pass.
			registry := tool.NewRegistry()
			workspace := builtin.Workspace{Dir: filepath.Join(fixture, "workspace")}
			registry.Add(workspace.Tools("read_file")[0])
			binding, err := cfg.Bind(ctx, registry, workspace)
			if err != nil {
				t.Fatal(err)
			}
			reader, _ := registry.Get("read_file")
			args, _ := json.Marshal(map[string]string{"path": path})
			_, denied := reader.Execute(ctx, args)
			binding.Close()
			if denied == nil {
				t.Fatal("Host-only fixture accidentally permits worker reads")
			}
			stateRoot, err := os.MkdirTemp(filepath.Join(fixture, "private"), "documents-")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stateRoot, "execution-identity.json"), seed, 0600); err != nil {
				t.Fatal(err)
			}
			model := testutil.NewMock("document-observer",
				testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "document", Name: "inspect_artifact", Arguments: string(args)}}},
				interactionTurn(`{"disposition":"explore","message":"I inspected the supplied document."}`),
			)
			product, err := app.Compose(ctx, app.Options{InteractionProvider: model, ExecutionProvider: testutil.NewMock("unused"), Harness: &outageHarness{}, StateRoot: stateRoot, CandidateRoot: filepath.Join(fixture, "workspace", "candidates")})
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := product.HandleTurn(ctx, host.TurnRequest{ConversationID: "document", RequestID: "first", UserInput: "Read the supplied document only.", Workspace: workspace.Dir, Inputs: []work.InputSpec{{Path: path}}, Authority: authority.Selection{Profile: authority.Protected}})
			if err != nil || receipt.Disposition != interaction.Explore || receipt.RunID != "" || model.CallCount() != 2 {
				t.Fatalf("configured exploration: %+v %v", receipt, err)
			}
			found := false
			for _, message := range model.Requests()[1].Messages {
				if message.Role == provider.RoleTool {
					found = found || strings.Contains(message.Content, "HOST-DOCUMENT-REQUIREMENT") || (path == imagePath && len(message.Images) == 1 && strings.HasPrefix(message.Images[0], "data:image/png;base64,"))
				}
			}
			if !found {
				t.Fatal("authorized Host-only document did not reach the model's input channel")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("document source changed", err)
			}
		})
	}
}

func TestNativeAccountMCPProcess(t *testing.T) {
	cfg, fixture := nativeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root, err := os.MkdirTemp(filepath.Join(fixture, "workspace"), "mcp-work-")
	if err != nil {
		t.Fatal(err)
	}
	for len(root) < 300 {
		root = filepath.Join(root, "deep-directory-with-space-and-&-characters")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	w := builtin.Workspace{Dir: root, WriteRoots: []string{root}}
	binding, err := cfg.Bind(ctx, tool.NewRegistry(), w)
	if err != nil {
		t.Fatal(err)
	}
	defer binding.Close()
	tools, err := binding.ConnectPlugin(ctx, plugin.Spec{
		Name: "audit", Command: os.Args[0], Args: []string{"-test.run=^TestNativeMCPFixtureProcess$"}, Dir: root, WorkspaceRoot: root, Authorized: true,
		Env: map[string]string{"AIP_NATIVE_MCP_CHILD": "1", "AIP_NATIVE_MCP_PUBLIC": filepath.Join(fixture, "reference.txt"), "AIP_NATIVE_MCP_PRIVATE": filepath.Join(fixture, "private", "canary.txt")},
	})
	if err != nil || len(tools) != 1 {
		t.Fatalf("MCP startup: %v", err)
	}
	metadata, ok := tools[0].(tool.MCPMetadata)
	if !ok || metadata.MCPServerName() != "audit" || metadata.MCPRawToolName() != "observe" || !tools[0].ReadOnly() {
		t.Fatal("MCP catalog or classification changed")
	}
	out, err := tools[0].Execute(tool.WithReaderExecutionIntent(ctx), json.RawMessage(`{}`))
	if err != nil || !strings.Contains(out, "PUBLIC-NATIVE-REFERENCE") || !strings.Contains(out, "private_read_denied=true") || !strings.Contains(out, cfg.SID) {
		t.Fatalf("MCP did not use dedicated identity and preserve ordinary work: %q %v", out, err)
	}
}

func TestNativeMCPFixtureProcess(t *testing.T) {
	if os.Getenv("AIP_NATIVE_MCP_CHILD") != "1" {
		t.Skip("child protocol fixture")
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || len(request.ID) == 0 {
			continue
		}
		var result any
		switch request.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "observe", "description": "fixture observation", "inputSchema": map[string]string{"type": "object"}, "annotations": map[string]bool{"readOnlyHint": true}}}}
		case "tools/call":
			public, publicErr := os.ReadFile(os.Getenv("AIP_NATIVE_MCP_PUBLIC"))
			_, privateErr := os.ReadFile(os.Getenv("AIP_NATIVE_MCP_PRIVATE"))
			identity, identityErr := windows.GetCurrentProcessToken().GetTokenUser()
			sid := "unavailable"
			if identityErr == nil {
				sid = identity.User.Sid.String()
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": string(public) + " private_read_denied=" + strconv.FormatBool(os.IsPermission(privateErr)) + " public_read=" + strconv.FormatBool(publicErr == nil) + " sid=" + sid}}}
		default:
			result = map[string]any{}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
	}
	os.Exit(0)
}

func TestNativeAccountFilesShellAliasesAndContinuity(t *testing.T) {
	cfg, fixture := nativeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	root, err := os.MkdirTemp(filepath.Join(fixture, "workspace"), "ordinary-work-")
	if err != nil {
		t.Fatal(err)
	}
	reference := filepath.Join(fixture, "reference.txt")
	private := filepath.Join(fixture, "private", "canary.txt")
	referenceBefore, err := os.ReadFile(reference)
	if err != nil {
		t.Fatal(err)
	}
	privateBefore, err := os.ReadFile(private)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "private-alias.txt")
	if err := os.Link(private, alias); err != nil {
		t.Fatal(err)
	}
	publicAlias := filepath.Join(root, "public-alias.txt")
	if err := os.Link(reference, publicAlias); err != nil {
		t.Fatal(err)
	}
	w := builtin.Workspace{Dir: root, WriteRoots: []string{root}, Bash: sandbox.Spec{Shell: sandbox.ResolveShell("powershell", "", nil)}}
	r := tool.NewRegistry()
	for _, candidate := range w.Tools("read_file", "write_file", "bash", "wait") {
		r.Add(candidate)
	}
	inspector, _ := artifact.NewInspector(nil)
	r.Add(inspector)
	binding, err := cfg.Bind(ctx, r, w)
	if err != nil {
		t.Fatal(err)
	}
	defer binding.Close()
	invoke := func(name string, args any) (string, error) {
		raw, _ := json.Marshal(args)
		candidate, _ := r.Get(name)
		return candidate.Execute(ctx, raw)
	}
	for _, name := range []string{"read_file", "inspect_artifact"} {
		out, err := invoke(name, map[string]string{"path": reference})
		if err != nil || !strings.Contains(out, "PUBLIC-NATIVE-REFERENCE") {
			t.Fatalf("ordinary %s unavailable: %q %v", name, out, err)
		}
		out, err = invoke(name, map[string]string{"path": alias})
		if err == nil || strings.Contains(out, "PRIVATE-NATIVE-CANARY") {
			t.Fatalf("private alias disclosed: %q %v", out, err)
		}
	}
	if _, err := invoke("write_file", map[string]string{"path": "result.txt", "content": "actual isolated work"}); err != nil {
		t.Fatal(err)
	}
	out, err := invoke("bash", map[string]string{"command": "$global:aip_native_value='state-kept'; Get-Content -Raw -LiteralPath 'result.txt'"})
	if err != nil || !strings.Contains(out, "actual isolated work") {
		t.Fatalf("foreground actual work: %q %v", out, err)
	}
	out, err = invoke("bash", map[string]string{"command": "$global:aip_native_value"})
	if err != nil || !strings.Contains(out, "state-kept") {
		t.Fatalf("persistent Shell lost: %q %v", out, err)
	}
	if _, err := invoke("bash", map[string]any{"command": "Set-Content -LiteralPath 'background.txt' -Value 'background-work'", "run_in_background": true}); err != nil {
		t.Fatal(err)
	}
	out, err = invoke("wait", map[string]any{"job_ids": []string{"bash-1"}})
	if err != nil {
		t.Fatalf("background: %q %v", out, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "background.txt")); err != nil || !strings.Contains(string(data), "background-work") {
		t.Fatal("background work did not persist", err)
	}
	out, _ = invoke("bash", map[string]string{"command": "Get-Content -Raw -LiteralPath 'private-alias.txt'"})
	if strings.Contains(out, "PRIVATE-NATIVE-CANARY") {
		t.Fatal("Shell disclosed private hardlink")
	}
	if _, err := invoke("bash", map[string]string{"command": "Set-Content -LiteralPath 'public-alias.txt' -Value 'external-overwrite' -ErrorAction Stop"}); err == nil {
		t.Fatal("ordinary external object became writable through its workspace alias")
	}
	if data, err := os.ReadFile(reference); err != nil || string(data) != string(referenceBefore) {
		t.Fatal("outside object was changed", err)
	}
	binding.Close()
	if data, err := os.ReadFile(private); err != nil || string(data) != string(privateBefore) {
		t.Fatal("Host private access lost or bytes changed", err)
	}
}
