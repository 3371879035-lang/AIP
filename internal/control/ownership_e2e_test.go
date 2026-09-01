package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
)

type blockingOwnershipHost struct {
	entered chan string
	release chan struct{}
	once    sync.Once
}

type capturingOwnershipHost struct {
	request chan AIPRunRequest
}

func (h *capturingOwnershipHost) HandleTurn(_ context.Context, turn AIPTurnRequest) (TurnReceipt, error) {
	h.request <- turn.Run
	return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionChat}, nil
}

func (*capturingOwnershipHost) Status() contract.AIPRunStatus { return contract.AIPRunStatus{} }

func (h *blockingOwnershipHost) HandleTurn(ctx context.Context, turn AIPTurnRequest) (TurnReceipt, error) {
	select {
	case h.entered <- turn.TurnID:
	case <-ctx.Done():
		return TurnReceipt{}, ctx.Err()
	}
	select {
	case <-h.release:
	case <-ctx.Done():
		return TurnReceipt{}, ctx.Err()
	}
	return TurnReceipt{TurnID: turn.TurnID, Disposition: TurnDispositionChat}, nil
}

func (*blockingOwnershipHost) Status() contract.AIPRunStatus { return contract.AIPRunStatus{} }

func (*blockingOwnershipHost) Workbench() contract.AIPWorkbenchView {
	return contract.AIPWorkbenchView{}
}

func TestOwnershipE2EAIPReferenceIsNotDisclosedBeforeHostAuthority(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "private-notes.txt"), []byte("local-only-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	controller := New(Options{WorkspaceRoot: root, AIPHost: &aipTestCoordinator{}})

	block, errs := controller.ResolveRefs(context.Background(), "review @private-notes.txt")
	if len(errs) != 0 {
		t.Fatalf("ResolveRefs errors = %v", errs)
	}
	if strings.Contains(block, "local-only-secret") {
		t.Fatalf("AIP reference content was disclosed before Host authority:\n%s", block)
	}
}

func TestOwnershipE2EAIPHostReceivesInputCapabilityInsteadOfFileBody(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "private-notes.txt")
	if err := os.WriteFile(path, []byte("local-only-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := &capturingOwnershipHost{request: make(chan AIPRunRequest, 1)}
	controller := New(Options{WorkspaceRoot: root, AIPHost: host})
	resolverCalled := false
	err := controller.runRefTurnWithResolverSync(context.Background(), "review @private-notes.txt", "review @private-notes.txt", "", "", func(context.Context, string) (string, []string) {
		resolverCalled = true
		return "local-only-secret", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	request := <-host.request
	if resolverCalled {
		t.Fatal("legacy reference resolver read the input before AIP Host authority")
	}
	if len(request.Inputs) != 1 || request.Inputs[0].LocalPath != path {
		t.Fatalf("Host inputs = %#v, want one explicit local input", request.Inputs)
	}
	if strings.Contains(request.Input, "local-only-secret") {
		t.Fatalf("Host prompt contained file body before authority: %q", request.Input)
	}
}

func TestOwnershipE2EExplicitInputOverridesDiscoveryDenyForReadOnlyUse(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".aip", "attachments", "plan.docx")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	authority := contract.NormalizeAuthorityEnvelope(contract.AuthorityEnvelope{
		ProjectRoot:  root,
		Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal, contract.AuthorityDiscloseModel},
		Inputs: []contract.AuthorityInput{{
			ID: "input-1", Kind: contract.AuthorityInputFile, LocalPath: path,
			Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal, contract.AuthorityDiscloseModel},
		}},
		ReadRoots: []string{"."}, DeniedRoots: []string{".aip"},
	})
	gate := newAIPPermissionGate(root, AIPPolicySpec{Authority: authority, ReadRoots: authority.ReadRoots, DeniedRoots: authority.DeniedRoots, ReadOnly: true})
	allow, reason, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"`+filepath.ToSlash(path)+`"}`), true)
	if err != nil || !allow {
		t.Fatalf("explicit input read allow=%t reason=%q err=%v", allow, reason, err)
	}
	allow, _, err = gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"`+filepath.ToSlash(path)+`"}`), false)
	if err != nil || allow {
		t.Fatalf("read-only input write allow=%t err=%v", allow, err)
	}
}

func TestOwnershipE2EWorkerProjectionCannotWidenAIPAuthority(t *testing.T) {
	root := t.TempDir()
	authority := contract.NormalizeAuthorityEnvelope(contract.AuthorityEnvelope{
		ProjectRoot: root,
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
			contract.AuthorityWriteWorkspace,
		},
		ReadRoots: []string{"src"}, WriteRoots: []string{"src"}, CreateRoots: []string{"src"},
	})
	gate := newAIPPermissionGate(root, AIPPolicySpec{
		Authority: authority,
		ReadRoots: []string{"."}, WriteRoots: []string{"."}, CreateRoots: []string{"."},
		ReadPaths: []string{"README.md"}, WritePaths: []string{"README.md"},
	})
	allow, _, err := gate.Check(context.Background(), "read_file", json.RawMessage(`{"path":"README.md"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("Worker read projection widened the AIP Authority beyond src/")
	}
	allow, _, err = gate.Check(context.Background(), "write_file", json.RawMessage(`{"path":"README.md","content":"changed"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("Worker write projection widened the AIP Authority beyond src/")
	}
}

func TestOwnershipE2EInstalledMCPConsumesTheSameAIPAuthority(t *testing.T) {
	root := t.TempDir()
	base := contract.AuthorityEnvelope{
		ProjectRoot: root,
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
		},
		ReadRoots: []string{"."},
	}
	gate := newAIPPermissionGate(root, AIPPolicySpec{Authority: base})
	allow, _, err := gate.Check(context.Background(), "mcp__docs__read", json.RawMessage(`{"query":"status"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("installed MCP bypassed missing SEND_TO_NETWORK authority")
	}

	base.Capabilities = append(base.Capabilities, contract.AuthoritySendNetwork)
	gate = newAIPPermissionGate(root, AIPPolicySpec{Authority: base})
	allow, reason, err := gate.Check(context.Background(), "mcp__docs__read", json.RawMessage(`{"query":"status"}`), true)
	if err != nil || !allow {
		t.Fatalf("read-only MCP lost granted network authority: allow=%t reason=%q err=%v", allow, reason, err)
	}
	allow, _, err = gate.Check(context.Background(), "mcp__tracker__update", json.RawMessage(`{"id":"1"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("MCP writer converted SEND_TO_NETWORK into EXTERNAL_EFFECT authority")
	}

	base.Capabilities = append(base.Capabilities, contract.AuthorityExternalEffect)
	gate = newAIPPermissionGate(root, AIPPolicySpec{Authority: base})
	allow, _, err = gate.Check(context.Background(), "mcp__tracker__update", json.RawMessage(`{"id":"1"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("automatic profile executed an external effect without the AIP Host decision port")
	}
	var actionFacts contract.ScopeRiskFacts
	gate = newAIPPermissionGate(root, AIPPolicySpec{
		Authority: base,
		AuthorizeAction: func(_ context.Context, facts contract.ScopeRiskFacts) (bool, error) {
			actionFacts = facts
			return true, nil
		},
	})
	allow, reason, err = gate.Check(context.Background(), "mcp__tracker__update", json.RawMessage(`{"id":"1"}`), false)
	if err != nil || !allow {
		t.Fatalf("MCP writer lost granted external authority: allow=%t reason=%q err=%v", allow, reason, err)
	}
	if !actionFacts.DataLeavesMachine || len(actionFacts.ExternalSideEffects) != 1 || len(actionFacts.NetworkDestinations) != 1 || actionFacts.NetworkDestinations[0] != "tracker" {
		t.Fatalf("AIP Host did not receive mechanical MCP action facts: %+v", actionFacts)
	}

	base.Profile = contract.AuthorityProfileProtected
	gate = newAIPPermissionGate(root, AIPPolicySpec{Authority: base})
	allow, _, err = gate.Check(context.Background(), "mcp__docs__read", json.RawMessage(`{"query":"status"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("protected profile skipped the AIP Host decision for an external reader")
	}

	base.Profile = contract.AuthorityProfileFull
	gate = newAIPPermissionGate(root, AIPPolicySpec{Authority: base})
	allow, reason, err = gate.Check(context.Background(), "mcp__tracker__update", json.RawMessage(`{"id":"1"}`), false)
	if err != nil || !allow {
		t.Fatalf("full-access profile recreated an ordinary action prompt: allow=%t reason=%q err=%v", allow, reason, err)
	}
}

func TestOwnershipE2EAllWorkspaceMutationToolsConsumeOneAuthority(t *testing.T) {
	root := t.TempDir()
	authority := contract.NormalizeAuthorityEnvelope(contract.AuthorityEnvelope{
		ProjectRoot: root,
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
			contract.AuthorityWriteWorkspace,
		},
		ReadRoots: []string{"src"}, WriteRoots: []string{"src"}, CreateRoots: []string{"src"},
	})
	gate := newAIPPermissionGate(root, AIPPolicySpec{Authority: authority})

	inside := map[string]json.RawMessage{
		"write_file":    json.RawMessage(`{"path":"src/new.go","content":"package sample"}`),
		"edit_file":     json.RawMessage(`{"path":"src/app.go","old_string":"old","new_string":"new"}`),
		"multi_edit":    json.RawMessage(`{"path":"src/app.go","edits":[]}`),
		"move_file":     json.RawMessage(`{"source_path":"src/old.go","destination_path":"src/new.go"}`),
		"notebook_edit": json.RawMessage(`{"path":"src/report.ipynb","cell_number":0,"new_source":"value"}`),
		"delete_range":  json.RawMessage(`{"path":"src/app.go","start_anchor":"start","end_anchor":"end"}`),
		"delete_symbol": json.RawMessage(`{"path":"src/app.go","name":"obsolete"}`),
	}
	for toolName, args := range inside {
		allow, reason, err := gate.Check(context.Background(), toolName, args, false)
		if err != nil || !allow {
			t.Errorf("authorized %s allow=%t reason=%q err=%v", toolName, allow, reason, err)
		}
	}

	allow, _, err := gate.Check(context.Background(), "move_file", json.RawMessage(`{"source_path":"src/old.go","destination_path":"outside.go"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if allow {
		t.Fatal("move_file escaped the single AIP Authority through its destination")
	}
}

func TestOwnershipContractRunRequestCarriesProfileAndResumeIdentity(t *testing.T) {
	typeOf := reflect.TypeOf(AIPRunRequest{})
	for _, field := range []string{"AuthorityProfile", "ResumeRunID"} {
		if _, ok := typeOf.FieldByName(field); !ok {
			t.Fatalf("AIPRunRequest has no %s field required for one Authority and same-Run resume", field)
		}
	}
}

func TestOwnershipE2EComposerAuthorizationMapsToOneAIPAuthorityProfile(t *testing.T) {
	tests := []struct {
		mode string
		want contract.AuthorityProfile
	}{
		{mode: ToolApprovalAsk, want: contract.AuthorityProfileProtected},
		{mode: ToolApprovalAuto, want: contract.AuthorityProfileAutomatic},
		{mode: ToolApprovalYolo, want: contract.AuthorityProfileFull},
		{mode: ToolApprovalDontAsk, want: contract.AuthorityProfileCustom},
	}
	for _, test := range tests {
		if got := authorityProfileForToolApproval(test.mode); got != test.want {
			t.Fatalf("authorityProfileForToolApproval(%q) = %q, want %q", test.mode, got, test.want)
		}
	}
}

func TestOwnershipE2EIndependentControllersCanRunConcurrently(t *testing.T) {
	host := &blockingOwnershipHost{entered: make(chan string, 2), release: make(chan struct{})}
	first := New(Options{AIPHost: host, WorkspaceRoot: t.TempDir()})
	second := New(Options{AIPHost: host, WorkspaceRoot: t.TempDir()})
	errCh := make(chan error, 2)
	go func() { errCh <- first.RunTurn(context.Background(), "first independent run") }()
	go func() { errCh <- second.RunTurn(context.Background(), "second independent run") }()

	for count := 0; count < 2; count++ {
		select {
		case <-host.entered:
		case <-time.After(3 * time.Second):
			host.once.Do(func() { close(host.release) })
			t.Fatal("independent AIP controllers were serialized before entering the Host")
		}
	}
	host.once.Do(func() { close(host.release) })
	for count := 0; count < 2; count++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent AIP run failed: %v", err)
		}
	}
}
