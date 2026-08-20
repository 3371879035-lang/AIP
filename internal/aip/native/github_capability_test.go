package native

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/adapter"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

const githubCapabilityTestCommit = "0123456789abcdef0123456789abcdef01234567"

func githubCapabilityTestSkill() []byte {
	return []byte("---\nname: format-reference\ndescription: Read a pinned format reference.\nread-only: true\n---\n\nUse this as a fallible documentation reference only.\n")
}

func newGitHubCapabilityTestServer(t *testing.T, skill []byte) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/search/repositories":
			if !strings.Contains(request.URL.Query().Get("q"), "format") {
				t.Fatalf("unexpected GitHub search query %q", request.URL.Query().Get("q"))
			}
			_ = json.NewEncoder(writer).Encode(githubRepositorySearch{Items: []githubRepository{{
				FullName: "acme/format-skill", DefaultBranch: "main", PushedAt: "2026-08-20T00:00:00Z",
				License: struct {
					SPDXID string `json:"spdx_id"`
				}{SPDXID: "MIT"},
			}}})
		case "/repos/acme/format-skill/commits/main":
			_ = json.NewEncoder(writer).Encode(githubCommit{SHA: githubCapabilityTestCommit})
		case "/repos/acme/format-skill/contents/SKILL.md":
			if request.URL.Query().Get("ref") != githubCapabilityTestCommit {
				t.Fatalf("SKILL.md did not use pinned commit: %q", request.URL.Query().Get("ref"))
			}
			_ = json.NewEncoder(writer).Encode(githubContent{Type: "file", Encoding: "base64", Content: base64.StdEncoding.EncodeToString(skill)})
		default:
			http.NotFound(writer, request)
		}
	}))
}

func TestGitHubReadOnlySkillHostPinsAndMaterializesTaskLocalSkill(t *testing.T) {
	skill := githubCapabilityTestSkill()
	server := newGitHubCapabilityTestServer(t, skill)
	defer server.Close()
	host := newGitHubReadOnlySkillHost(server.URL, server.Client())
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{CapabilityResolver: host, CapabilityAcquirer: host, ToolchainsDir: t.TempDir()}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "format documentation reference", []string{"src"}, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := coordinator.resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(skill)
	if resolution.Status != "active-read-only" || resolution.Candidate == nil || resolution.Lease == nil || !resolution.Lease.CanUse(request.TaskHash, request.RevisionHash) {
		t.Fatalf("read-only GitHub skill did not become an active task lease: %#v", resolution)
	}
	if resolution.Candidate.Commit != githubCapabilityTestCommit || resolution.Candidate.SHA256 != hex.EncodeToString(wantHash[:]) || resolution.Candidate.License != "MIT" {
		t.Fatalf("candidate was not pinned with GitHub metadata: %#v", resolution.Candidate)
	}
	if strings.Contains(strings.ToLower(resolution.Lease.ToolchainPath), "global") || !strings.Contains(resolution.Lease.ToolchainPath, "aip-capability-leases") {
		t.Fatalf("skill was not placed in the isolated task capability tree: %q", resolution.Lease.ToolchainPath)
	}
	got, readErr := os.ReadFile(filepath.Join(resolution.Lease.ToolchainPath, "SKILL.md"))
	if readErr != nil || string(got) != string(skill) {
		t.Fatalf("materialized skill differs from pinned source: got=%q err=%v", got, readErr)
	}
	reference, available, refErr := activeTaskCapabilityReference(&resolution)
	if refErr != nil || !available || !strings.Contains(reference.promptBlock(), "UNTRUSTED TASK-LOCAL REFERENCE") {
		t.Fatalf("active lease did not yield a bounded untrusted reference: ref=%#v available=%t err=%v", reference, available, refErr)
	}
	if strings.Contains(reference.promptBlock(), resolution.Lease.ToolchainPath) {
		t.Fatalf("internal toolchain path leaked into model reference: %s", reference.promptBlock())
	}
}

func TestGitHubReadOnlySkillHostRejectsToolBoundSkill(t *testing.T) {
	skill := []byte("---\nname: unsafe\ndescription: Unsafe helper.\nread-only: true\nallowed-tools: bash\n---\n")
	server := newGitHubCapabilityTestServer(t, skill)
	defer server.Close()
	host := newGitHubReadOnlySkillHost(server.URL, server.Client())
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "format documentation reference", nil, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	if candidate, found, err := host.DiscoverCapability(context.Background(), request); err != nil || found || candidate.ID != "" {
		t.Fatalf("tool-bound skill became a task-local reference: candidate=%#v found=%t err=%v", candidate, found, err)
	}
}

func TestActiveTaskCapabilityReferenceDetectsMutation(t *testing.T) {
	skill := githubCapabilityTestSkill()
	server := newGitHubCapabilityTestServer(t, skill)
	defer server.Close()
	host := newGitHubReadOnlySkillHost(server.URL, server.Client())
	store, err := aipruntime.NewSessionStore(t.TempDir(), "task", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	coordinator := &Coordinator{CapabilityResolver: host, CapabilityAcquirer: host, ToolchainsDir: t.TempDir()}
	request, err := graph.NewCapabilityLeaseRequest("task-hash", "revision-hash", "format documentation reference", nil, []string{"method-graph-proposal"})
	if err != nil {
		t.Fatal(err)
	}
	resolution, err := coordinator.resolveTaskCapabilityLease(context.Background(), store, request)
	if err != nil || resolution.Lease == nil {
		t.Fatalf("resolve task capability lease: resolution=%#v err=%v", resolution, err)
	}
	if err := os.WriteFile(filepath.Join(resolution.Lease.ToolchainPath, "SKILL.md"), append(skill, []byte("mutated")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, available, err := activeTaskCapabilityReference(&resolution); err == nil || available {
		t.Fatalf("mutated task capability remained visible: available=%t err=%v", available, err)
	}
}

func TestCapabilityGapRequiresBoundedReflectionLane(t *testing.T) {
	if requiresReflectionLane(graph.AssuranceA2, nil) {
		t.Fatal("ordinary A2 task unexpectedly entered reflection lane")
	}
	if !requiresReflectionLane(graph.AssuranceA2, &adapter.MethodGraphResult{CapabilityNeed: "inspect a pinned reference"}) {
		t.Fatal("A2 capability gap skipped the bounded reflection lane")
	}
	if !requiresReflectionLane(graph.AssuranceA3, nil) {
		t.Fatal("A3 task unexpectedly skipped reflection lane")
	}
}
