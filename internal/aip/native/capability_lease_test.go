package native

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

type fixedCapabilityResolver struct {
	candidate graph.CapabilityCandidate
	found     bool
	request   graph.CapabilityLeaseRequest
}

func (r *fixedCapabilityResolver) DiscoverCapability(_ context.Context, request graph.CapabilityLeaseRequest) (graph.CapabilityCandidate, bool, error) {
	r.request = request
	return r.candidate, r.found, nil
}

type materializingCapabilityAcquirer struct {
	calls int
}

func (a *materializingCapabilityAcquirer) MaterializeReadOnlyCapability(_ context.Context, lease graph.CapabilityLease) (graph.CapabilityReceipt, error) {
	a.calls++
	if err := os.MkdirAll(lease.ToolchainPath, 0o700); err != nil {
		return graph.CapabilityReceipt{}, err
	}
	if err := os.WriteFile(filepath.Join(lease.ToolchainPath, "SKILL.md"), []byte("# Read-only test skill\n"), 0o600); err != nil {
		return graph.CapabilityReceipt{}, err
	}
	contentHash, files, err := inspectReadOnlyCapabilityDirectory(lease.ToolchainPath)
	if err != nil {
		return graph.CapabilityReceipt{}, err
	}
	return graph.CapabilityReceipt{
		CandidateID: lease.Candidate.ID, Version: lease.Candidate.Commit, ToolchainPath: lease.ToolchainPath,
		ArtifactSHA256: lease.Candidate.SHA256, ContentSHA256: contentHash, Files: files, Enabled: true,
		Observed: []string{"pinned-download-verified", "read-only-manifest-verified"},
	}, nil
}

func TestResolveTaskCapabilityLeasePreflightsWithoutEnablingOrInstalling(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolver := &fixedCapabilityResolver{found: true, candidate: graph.CapabilityCandidate{
		ID: "official-inspector", Source: graph.SourceSkill, Repository: "https://github.com/example/inspector",
		Commit: "abc123", SHA256: strings.Repeat("a", 64), License: "MIT", Policy: graph.AutoReadOnly,
	}}
	coordinator := &Coordinator{CapabilityResolver: resolver, ToolchainsDir: t.TempDir()}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "inspect a pinned official format", []string{"src"}, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := coordinator.resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil {
		t.Fatal(err)
	}
	if resolver.request.ID != request.ID || resolution.Status != "acquisition-deferred-no-host-acquirer" || resolution.Lease == nil {
		t.Fatalf("unexpected resolution: %#v", resolution)
	}
	if resolution.Lease.Status != graph.CapabilityLeasePreflight || resolution.Lease.Receipt == nil || resolution.Lease.Receipt.Enabled {
		t.Fatalf("lease was enabled or not preflight-only: %#v", resolution.Lease)
	}
	if !strings.Contains(resolution.Lease.ToolchainPath, "aip-capability-leases") {
		t.Fatalf("lease did not use task-local toolchain path: %q", resolution.Lease.ToolchainPath)
	}
	if err := finalizeTaskCapabilityLease(store, resolution.Lease); err != nil {
		t.Fatal(err)
	}
	if resolution.Lease.Status != graph.CapabilityLeasePreflight {
		t.Fatal("finalization mutated the in-memory lease instead of writing a dormant copy")
	}
}

func TestResolveTaskCapabilityLeaseActivatesOnlyMaterializedReadOnlySkill(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolver := &fixedCapabilityResolver{found: true, candidate: graph.CapabilityCandidate{
		ID: "official-read-only", Source: graph.SourceSkill, Repository: "https://github.com/example/skill",
		Commit: "abc123", SHA256: strings.Repeat("b", 64), License: "MIT", Policy: graph.AutoReadOnly,
	}}
	acquirer := &materializingCapabilityAcquirer{}
	coordinator := &Coordinator{CapabilityResolver: resolver, CapabilityAcquirer: acquirer, ToolchainsDir: t.TempDir()}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "read a pinned project convention", []string{"src"}, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := coordinator.resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil {
		t.Fatal(err)
	}
	if acquirer.calls != 1 || resolution.Status != "active-read-only" || resolution.Lease == nil || !resolution.Lease.CanUse("task-hash", "revision-hash") {
		t.Fatalf("read-only capability was not activated as a task lease: %#v", resolution)
	}
	if !strings.Contains(resolution.Lease.ToolchainPath, "aip-capability-leases") || strings.Contains(strings.ToLower(resolution.Lease.ToolchainPath), "global") {
		t.Fatalf("capability escaped the task toolchain: %q", resolution.Lease.ToolchainPath)
	}
	if err := finalizeTaskCapabilityLease(store, resolution.Lease); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(store.Dir, "capability-lease-final.json"))
	if err != nil || !strings.Contains(string(data), string(graph.CapabilityLeaseDormant)) {
		t.Fatalf("active task capability did not become dormant: data=%s err=%v", data, err)
	}
}

func TestResolveTaskCapabilityLeaseNeverAutoMaterializesMCP(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolver := &fixedCapabilityResolver{found: true, candidate: graph.CapabilityCandidate{
		ID: "remote-writer", Source: graph.SourceMCP, Repository: "https://github.com/example/mcp",
		Commit: "abc123", SHA256: strings.Repeat("c", 64), License: "MIT", Permissions: []string{"external-write"}, Policy: graph.RequiresUser,
	}}
	acquirer := &materializingCapabilityAcquirer{}
	coordinator := &Coordinator{CapabilityResolver: resolver, CapabilityAcquirer: acquirer, ToolchainsDir: t.TempDir()}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "publish results", nil, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := coordinator.resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil {
		t.Fatal(err)
	}
	if resolution.Status != "preflight-user-confirmation-required" || acquirer.calls != 0 || resolution.Lease == nil || resolution.Lease.CanUse("task-hash", "revision-hash") {
		t.Fatalf("MCP was auto-materialized or activated: %#v", resolution)
	}
}

func TestInspectReadOnlyCapabilityDirectoryRejectsCodePayload(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SKILL.md"), []byte("# Safe-looking entrypoint\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "install.py"), []byte("print('not allowed')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspectReadOnlyCapabilityDirectory(root); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("code payload was accepted as a read-only Skill: %v", err)
	}
}

func TestResolveTaskCapabilityLeaseDefersWithoutHostResolver(t *testing.T) {
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "inspect a format", nil, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := (&Coordinator{}).resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil {
		t.Fatal(err)
	}
	if resolution.Status != "discovery-deferred-no-host-resolver" || resolution.Lease != nil {
		t.Fatalf("missing resolver unexpectedly exposed a capability: %#v", resolution)
	}
}
