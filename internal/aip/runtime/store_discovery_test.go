package runtime

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/experience"
	"reasonix/internal/aip/projectmemory"
)

func experienceStoreForSession(t *testing.T, store *SessionStore) (experience.Store, string) {
	t.Helper()
	home, projectRoot := store.ProjectMemoryScope()
	memoryStore, key, err := projectmemory.ExperienceStore(home, projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	return memoryStore, key
}

func TestExperienceStoreIsStablePerProjectAndDoesNotExposeProjectPath(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(t.TempDir(), "private-project")
	first, err := NewSessionStore(home, "first request", projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSessionStore(home, "second request", projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	firstStore, firstKey := experienceStoreForSession(t, first)
	secondStore, secondKey := experienceStoreForSession(t, second)
	if firstKey != secondKey || filepath.Clean(firstStore.Dir) != filepath.Clean(secondStore.Dir) {
		t.Fatalf("experience stores do not share project scope: first=%q/%q second=%q/%q", firstKey, firstStore.Dir, secondKey, secondStore.Dir)
	}
	if filepath.Base(firstStore.Dir) != firstKey[:16] || filepath.Clean(firstStore.Dir) == filepath.Clean(projectRoot) {
		t.Fatalf("experience store exposes project path: %q", firstStore.Dir)
	}
	if _, err := firstStore.AppendEpisode(experience.MemoryEpisode{
		ID: "episode-1", ProjectKey: firstKey, TaskRevision: "task-a", RepositoryHash: "repo-a", Goal: "fix parser",
		Facts:   []experience.MemoryFact{{ID: "fact-1", Statement: "baseline failed", EvidenceIDs: []string{"baseline"}}},
		Outcome: experience.Outcome{Summary: "verified", HarnessVerified: true, EvidenceIDs: []string{"verification"}},
	}); err != nil {
		t.Fatal(err)
	}
	got, err := secondStore.Episodes()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "episode-1" {
		t.Fatalf("second session did not recover shared experience: %+v", got)
	}
}

func TestExperienceStoreCanUseOneDurableHomeAcrossIsolatedRunHomes(t *testing.T) {
	durableHome := t.TempDir()
	projectRoot := filepath.Join(t.TempDir(), "private-project")
	first, err := NewSessionStore(filepath.Join(t.TempDir(), "run-one"), "first request", projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewSessionStore(filepath.Join(t.TempDir(), "run-two"), "second request", projectRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SetExperienceHome(durableHome); err != nil {
		t.Fatal(err)
	}
	if err := second.SetExperienceHome(durableHome); err != nil {
		t.Fatal(err)
	}
	firstStore, firstKey := experienceStoreForSession(t, first)
	secondStore, secondKey := experienceStoreForSession(t, second)
	if firstKey != secondKey || filepath.Clean(firstStore.Dir) != filepath.Clean(secondStore.Dir) {
		t.Fatalf("durable experience stores do not share project scope: first=%q/%q second=%q/%q", firstKey, firstStore.Dir, secondKey, secondStore.Dir)
	}
	if filepath.Dir(filepath.Dir(firstStore.Dir)) != filepath.Clean(durableHome) {
		t.Fatalf("experience store escaped durable root: %q", firstStore.Dir)
	}
}

func TestSessionStoreJSONRoundTripsChinesePathWithoutBOM(t *testing.T) {
	home := filepath.Join(t.TempDir(), "AI编程证据")
	store, err := NewSessionStore(home, "修复中文路径", `D:\\步进电机`)
	if err != nil {
		t.Fatal(err)
	}
	want := struct {
		Path string `json:"path"`
	}{Path: `D:\\步进电机\\测试.py`}
	path, err := store.WriteJSON("utf8-roundtrip.json", want)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("JSON artifact unexpectedly contains a UTF-8 BOM")
	}
	var got struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Path != want.Path {
		t.Fatalf("UTF-8 path changed: got %q want %q", got.Path, want.Path)
	}
}

func TestWriteArtifactRoundTripsToolTranscriptUTF8WithoutBOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alignment-transcript.jsonl")
	want := []byte("{\"tool\":\"read_file\",\"output\":\"1→中文内容\"}\n")
	if err := WriteArtifact(path, want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) {
		t.Fatal("transcript artifact unexpectedly contains a UTF-8 BOM")
	}
	if !bytes.Equal(raw, want) {
		t.Fatalf("UTF-8 transcript changed: got %q want %q", raw, want)
	}
}

func TestSessionStoreNativeBudgetClearsLegacyUSD(t *testing.T) {
	store, err := NewSessionStore(t.TempDir(), "cost evidence", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateResult("review", "", "", "", 1.23); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateBudget(contract.BudgetStatus{Spent: contract.Money{Amount: 0.04, Currency: "CNY"}}); err != nil {
		t.Fatal(err)
	}
	if store.Status.SpentUSD != 0 || store.Status.Budget.Spent.Currency != "CNY" {
		t.Fatalf("native CNY budget retained a legacy USD value: %+v", store.Status)
	}
}

func TestConfigureProcessHomeDoesNotReplaceReasonixConfigurationOrCache(t *testing.T) {
	t.Setenv("AIP_REASONIX_HOME", filepath.Join(t.TempDir(), "aip-artifacts"))
	t.Setenv("REASONIX_HOME", filepath.Join(t.TempDir(), "reasonix-config"))
	t.Setenv("REASONIX_CACHE_HOME", filepath.Join(t.TempDir(), "reasonix-cache"))
	wantHome, wantCache := os.Getenv("REASONIX_HOME"), os.Getenv("REASONIX_CACHE_HOME")
	if _, err := ConfigureProcessHome(); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("REASONIX_HOME") != wantHome || os.Getenv("REASONIX_CACHE_HOME") != wantCache {
		t.Fatalf("diagnostic entry replaced Reasonix config/cache: home=%q cache=%q", os.Getenv("REASONIX_HOME"), os.Getenv("REASONIX_CACHE_HOME"))
	}
}

func TestDefaultHomeHonorsLegacyAIPHomeForArtifactIsolation(t *testing.T) {
	t.Setenv("AIP_REASONIX_HOME", "")
	want := filepath.Join(t.TempDir(), "legacy-aip-artifacts")
	t.Setenv("AIP_HOME", want)
	got, err := DefaultHome()
	if err != nil {
		t.Fatal(err)
	}
	want, err = filepath.Abs(want)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(got) != filepath.Clean(want) {
		t.Fatalf("DefaultHome() = %q, want legacy AIP_HOME %q", got, want)
	}
}

func TestSessionStoreTransitionsAndReopensTrace(t *testing.T) {
	home := t.TempDir()
	store, err := NewSessionStore(home, "fix parser", "C:/project")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Transition(contract.StateAligning, "alignment.started", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.Transition(contract.StateAwaitingScope, "scope.proposed", "scope.json", "low"); err != nil {
		t.Fatal(err)
	}
	if err := store.Transition(contract.StateExecuting, "bad", "", ""); err == nil {
		t.Fatal("invalid state jump was accepted")
	}
	reopened, err := OpenSessionStore(home, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	events, err := reopened.Events()
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status.State != contract.StateAwaitingScope || len(events) != 3 || events[2].Type != "scope.proposed" {
		t.Fatalf("reopened=%+v events=%+v", reopened.Status, events)
	}
}

func TestLinkedSessionStoreLivesBesideParentReasonixSession(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "sessions", "parent.jsonl")
	if err := os.MkdirAll(filepath.Dir(parent), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := NewLinkedSessionStore(parent, "create a new experiment", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wantRoot := filepath.Join(filepath.Dir(parent), "aip-runs")
	if filepath.Clean(store.Home) != filepath.Clean(wantRoot) {
		t.Fatalf("linked run home = %q, want %q", store.Home, wantRoot)
	}
	if filepath.Clean(filepath.Dir(store.Dir)) != filepath.Clean(wantRoot) {
		t.Fatalf("linked run dir = %q, want direct child of %q", store.Dir, wantRoot)
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		t.Fatal(err)
	}
	if store.Status.ParentSessionID != parent {
		t.Fatalf("parent session = %q, want %q", store.Status.ParentSessionID, parent)
	}
	reopened, err := OpenLinkedSessionStore(parent, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(reopened.Dir) != filepath.Clean(store.Dir) {
		t.Fatalf("reopened dir = %q, want %q", reopened.Dir, store.Dir)
	}
}

func TestSessionStoreProjectsGraphAuthorityWithoutRevalidatingWorkflow(t *testing.T) {
	store, err := NewSessionStore(t.TempDir(), "graph projection", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ProjectState(contract.StateVerifying, "graph.harness.completed", "", "attempt-1"); err != nil {
		t.Fatal(err)
	}
	if err := store.ProjectState(contract.StatePrecheck, "graph.precheck.completed", "", "attempt-2"); err != nil {
		t.Fatalf("GraphRunner repair projection was rejected by a second workflow authority: %v", err)
	}
	reopened, err := OpenSessionStore(store.Home, store.Status.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status.State != contract.StatePrecheck {
		t.Fatalf("projected graph state = %q, want %q", reopened.Status.State, contract.StatePrecheck)
	}
}

func TestDiscoverProjectFindsNamedFunctionAndAdjacentTests(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"parser.py":      "def parse_retry_after(value):\n    return int(value)\n",
		"test_parser.py": "from parser import parse_retry_after\n\ndef test_seconds():\n    assert parse_retry_after('1s') == 1\n",
		"other.py":       "def unrelated():\n    return True\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	discovery, err := DiscoverProject(root, "Fix parse_retry_after so values ending in s work")
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Trusted.WritePaths) != 1 || discovery.Trusted.WritePaths[0] != "parser.py" {
		t.Fatalf("write paths = %v", discovery.Trusted.WritePaths)
	}
	if len(discovery.EvidencePaths) != 2 || len(discovery.Commands) != 1 || discovery.Commands[0].ID != "python-pytest" {
		t.Fatalf("discovery = %+v", discovery)
	}
}

func TestDiscoverProjectStopsWhenExactScopeCannotBeDerived(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := DiscoverProject(root, "make it better"); err != ErrNeedsScope {
		t.Fatalf("error = %v, want needs scope", err)
	}
}

func TestInspectProjectDoesNotRequireAnExactWriteScope(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inspection, err := InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Snapshot.SHA256 == "" || len(inspection.Snapshot.Files) != 1 {
		t.Fatalf("inspection = %+v", inspection)
	}
	if _, err := DeriveScope(inspection, "make it better"); err != ErrNeedsScope {
		t.Fatalf("DeriveScope error = %v, want needs scope", err)
	}
}

func TestInspectProjectPathsDiscoversCommandsWithoutReadingExtraFiles(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"string_tools.py":      "def normalize_label(value):\n    return value\n",
		"test_string_tools.py": "def test_label():\n    assert True\n",
		"private_notes.txt":    "must remain outside the snapshot\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := InspectProjectPaths(root, []string{"string_tools.py", "test_string_tools.py"})
	if err != nil {
		t.Fatal(err)
	}
	if len(inspection.Snapshot.Files) != 2 {
		t.Fatalf("restricted snapshot files = %#v", inspection.Snapshot.Files)
	}
	for _, file := range inspection.Snapshot.Files {
		if file.Path == "private_notes.txt" {
			t.Fatal("restricted inspection read an undeclared file")
		}
	}
	if len(inspection.Commands) != 1 || inspection.Commands[0].ID != "python-pytest" {
		t.Fatalf("restricted commands = %#v", inspection.Commands)
	}
}

func TestInspectProjectPrefersStructuredStaticVerificationCommand(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"app.py":           "def value(): return 1\n",
		"test_app.py":      "import unittest\n",
		".aip/verify.ps1":  "throw 'nested shell verifier must not run'\n",
		".aip/verify.json": `{"version":"aip.verify/v1","id":"python-unittest","command":"python -B -m unittest discover -s . -p test_*.py -q","timeout_seconds":120}`,
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inspection, err := InspectProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(inspection.Commands) != 1 || inspection.Commands[0].ID != "python-unittest" || inspection.Commands[0].Command[:6] != "python" {
		t.Fatalf("commands = %+v", inspection.Commands)
	}
}
