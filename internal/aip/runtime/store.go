package runtime

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"reasonix/internal/aip/contract"
)

type SessionStatus struct {
	Version         string                `json:"version"`
	SessionID       string                `json:"session_id"`
	Request         string                `json:"request"`
	ProjectRoot     string                `json:"project_root"`
	ParentSessionID string                `json:"parent_session_id"`
	State           contract.State        `json:"state"`
	CurrentNode     string                `json:"current_node"`
	StopReason      string                `json:"stop_reason"`
	ProgramSHA256   string                `json:"program_sha256"`
	PatchSHA256     string                `json:"patch_sha256"`
	SpentUSD        float64               `json:"spent_usd"`
	Budget          contract.BudgetStatus `json:"budget"`
	CreatedAt       string                `json:"created_at"`
	UpdatedAt       string                `json:"updated_at"`
}

type SessionStore struct {
	mu             sync.Mutex
	Home           string
	ExperienceHome string
	Dir            string
	sessionsRoot   string
	Status         SessionStatus
	sequence       int64
}

// ProjectMemoryScope exposes only the durable root and project identity.
// Runtime owns session persistence; higher layers decide which memory policy
// or store implementation, if any, should use this scope.
func (s *SessionStore) ProjectMemoryScope() (home, projectRoot string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	projectRoot = filepath.Clean(s.Status.ProjectRoot)
	home = s.ExperienceHome
	if strings.TrimSpace(home) == "" {
		home = s.Home
	}
	return home, projectRoot
}

// SetExperienceHome separates durable project experience from per-session
// execution artifacts. A caller may point successive Reasonix sessions at one
// stable root without exposing a project path in the memory directory name.
func (s *SessionStore) SetExperienceHome(home string) error {
	home = strings.TrimSpace(home)
	if home == "" {
		return errors.New("experience home is required")
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.ExperienceHome = abs
	s.mu.Unlock()
	return nil
}

func DefaultHome() (string, error) {
	if value := strings.TrimSpace(os.Getenv("AIP_REASONIX_HOME")); value != "" {
		return filepath.Abs(value)
	}
	// AIP_HOME was the public state-directory variable before the native
	// Reasonix integration. Keep it as an artifact-only compatibility alias;
	// neither variable changes Reasonix configuration or provider cache paths.
	if value := strings.TrimSpace(os.Getenv("AIP_HOME")); value != "" {
		return filepath.Abs(value)
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			return filepath.Join(appData, "aip-reasonix"), nil
		}
	}
	configDir, err := os.UserConfigDir()
	if err == nil && configDir != "" {
		return filepath.Join(configDir, "aip-reasonix"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".aip-reasonix"), nil
}

func ConfigureProcessHome() (string, error) {
	home, err := DefaultHome()
	if err != nil {
		return "", err
	}
	home, err = filepath.Abs(home)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	if err := os.Setenv("AIP_REASONIX_NATIVE", "1"); err != nil {
		return "", err
	}
	return home, nil
}

func (s *SessionStore) LinkParent(parentSessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Status.ParentSessionID = strings.TrimSpace(parentSessionID)
	s.Status.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return s.writeStatusLocked()
}

func NewSessionStore(home, request, projectRoot string) (*SessionStore, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = DefaultHome()
		if err != nil {
			return nil, err
		}
	}
	return newSessionStore(home, filepath.Join(home, "aip-sessions"), request, projectRoot)
}

// NewLinkedSessionStore creates an AIP run beneath the owning Reasonix
// conversation. The parent controller remains the session authority; this
// store only owns immutable AIP evidence for one programming run. Keeping the
// artifacts adjacent to the parent transcript avoids a second production
// session root while preserving the conventional aip-sessions layout for
// standalone diagnostics and backwards-compatible CLI commands.
func NewLinkedSessionStore(parentSessionPath, request, projectRoot string) (*SessionStore, error) {
	parentSessionPath = strings.TrimSpace(parentSessionPath)
	if parentSessionPath == "" {
		return nil, errors.New("linked AIP session requires a parent Reasonix session path")
	}
	parent, err := filepath.Abs(parentSessionPath)
	if err != nil {
		return nil, fmt.Errorf("resolve parent Reasonix session: %w", err)
	}
	home := filepath.Join(filepath.Dir(parent), "aip-runs")
	store, err := newSessionStore(home, home, request, projectRoot)
	if err != nil {
		return nil, err
	}
	if err := store.LinkParent(parent); err != nil {
		return nil, err
	}
	return store, nil
}

func newSessionStore(home, sessions, request, projectRoot string) (*SessionStore, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	sessions, err = filepath.Abs(sessions)
	if err != nil {
		return nil, err
	}
	hash, err := contract.SHA256(struct {
		Request string `json:"request"`
		Root    string `json:"root"`
	}{strings.TrimSpace(request), filepath.Clean(projectRoot)})
	if err != nil {
		return nil, err
	}
	base := time.Now().UTC().Format("20060102T150405.000Z") + "-" + hash[:8]
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		return nil, err
	}
	var id, dir string
	for i := 0; i < 100; i++ {
		id = base
		if i > 0 {
			id = fmt.Sprintf("%s-%02d", base, i)
		}
		dir = filepath.Join(sessions, id)
		if err := os.Mkdir(dir, 0o700); err == nil {
			break
		} else if !os.IsExist(err) {
			return nil, err
		}
	}
	if dir == "" {
		return nil, errors.New("could not allocate unique AIP session directory")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	store := &SessionStore{
		Home: home, Dir: dir, sessionsRoot: sessions,
		Status: SessionStatus{
			Version: contract.Version, SessionID: id, Request: strings.TrimSpace(request),
			ProjectRoot: filepath.Clean(projectRoot), State: contract.StateChat,
			CreatedAt: now, UpdatedAt: now,
		},
	}
	if err := store.writeStatusLocked(); err != nil {
		return nil, err
	}
	if err := store.appendEventLocked("session.created", "", ""); err != nil {
		return nil, err
	}
	return store, nil
}

func OpenSessionStore(home, sessionID string) (*SessionStore, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = DefaultHome()
		if err != nil {
			return nil, err
		}
	}
	if filepath.Base(sessionID) != sessionID || strings.ContainsAny(sessionID, `/\`) {
		return nil, errors.New("invalid AIP session id")
	}
	return openSessionStore(home, filepath.Join(home, "aip-sessions"), sessionID)
}

// OpenLinkedSessionStore opens evidence attached to one parent Reasonix
// session. Callers must supply the same parent path used to create the run;
// arbitrary sibling traversal is deliberately not accepted.
func OpenLinkedSessionStore(parentSessionPath, sessionID string) (*SessionStore, error) {
	parentSessionPath = strings.TrimSpace(parentSessionPath)
	if parentSessionPath == "" {
		return nil, errors.New("linked AIP session requires a parent Reasonix session path")
	}
	parent, err := filepath.Abs(parentSessionPath)
	if err != nil {
		return nil, fmt.Errorf("resolve parent Reasonix session: %w", err)
	}
	home := filepath.Join(filepath.Dir(parent), "aip-runs")
	return openSessionStore(home, home, sessionID)
}

func openSessionStore(home, sessions, sessionID string) (*SessionStore, error) {
	if filepath.Base(sessionID) != sessionID || strings.ContainsAny(sessionID, `/\\`) {
		return nil, errors.New("invalid AIP session id")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	sessions, err = filepath.Abs(sessions)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(sessions, sessionID)
	data, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return nil, err
	}
	var status SessionStatus
	if err := json.Unmarshal(data, &status); err != nil {
		return nil, err
	}
	store := &SessionStore{Home: home, Dir: dir, sessionsRoot: sessions, Status: status}
	events, err := store.Events()
	if err != nil {
		return nil, err
	}
	if len(events) > 0 {
		store.sequence = events[len(events)-1].Sequence
	}
	return store, nil
}

func LatestSessionID(home string) (string, error) {
	if strings.TrimSpace(home) == "" {
		var err error
		home, err = DefaultHome()
		if err != nil {
			return "", err
		}
	}
	entries, err := os.ReadDir(filepath.Join(home, "aip-sessions"))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			ids = append(ids, entry.Name())
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return "", nil
	}
	return ids[len(ids)-1], nil
}

func (s *SessionStore) Transition(to contract.State, eventType, artifact, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Status.State != to {
		if err := Transition(s.Status.State, to); err != nil {
			return err
		}
		s.Status.State = to
	}
	s.Status.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.writeStatusLocked(); err != nil {
		return err
	}
	return s.appendEventLocked(eventType, artifact, detail)
}

// ProjectState records the state chosen by an external workflow authority.
// Unlike Transition, it does not validate an independent state machine: the
// GraphRunner has already validated and committed the graph step. This keeps
// the session status useful for CLI/Desktop display without making it a second
// orchestration authority.
func (s *SessionStore) ProjectState(to contract.State, eventType, artifact, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Status.State = to
	s.Status.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.writeStatusLocked(); err != nil {
		return err
	}
	return s.appendEventLocked(eventType, artifact, detail)
}

func (s *SessionStore) UpdateResult(currentNode, stopReason, programHash, patchHash string, spentUSD float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Status.CurrentNode = strings.TrimSpace(currentNode)
	s.Status.StopReason = strings.TrimSpace(stopReason)
	if programHash != "" {
		s.Status.ProgramSHA256 = programHash
	}
	if patchHash != "" {
		s.Status.PatchSHA256 = patchHash
	}
	s.Status.SpentUSD = spentUSD
	s.Status.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return s.writeStatusLocked()
}

func (s *SessionStore) UpdateBudget(status contract.BudgetStatus) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Status.Budget = status
	if status.Spent.Currency == "USD" {
		s.Status.SpentUSD = status.Spent.Amount
	} else {
		s.Status.SpentUSD = 0
	}
	s.Status.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return s.writeStatusLocked()
}

func (s *SessionStore) Record(eventType, artifact, detail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendEventLocked(eventType, artifact, detail)
}

func (s *SessionStore) WriteJSON(name string, value any) (string, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return s.Write(name, append(data, '\n'))
}

func (s *SessionStore) Write(name string, data []byte) (string, error) {
	if filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return "", errors.New("artifact name must be a single file name")
	}
	path := filepath.Join(s.Dir, name)
	if err := WriteArtifact(path, data); err != nil {
		return "", err
	}
	return path, nil
}

func (s *SessionStore) Events() ([]contract.AIPEvent, error) {
	path := filepath.Join(s.Dir, "events.jsonl")
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var events []contract.AIPEvent
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var item contract.AIPEvent
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			return nil, err
		}
		events = append(events, item)
	}
	return events, scanner.Err()
}

func (s *SessionStore) appendEventLocked(eventType, artifact, detail string) error {
	s.sequence++
	e := contract.AIPEvent{
		Version: contract.Version, Sequence: s.sequence, SessionID: s.Status.SessionID,
		State: s.Status.State, Type: eventType, Artifact: artifact, Detail: detail,
	}
	data, err := contract.CanonicalJSON(e)
	if err != nil {
		return err
	}
	path := filepath.Join(s.Dir, "events.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (s *SessionStore) writeStatusLocked() error {
	data, err := json.MarshalIndent(s.Status, "", "  ")
	if err != nil {
		return err
	}
	return WriteArtifact(filepath.Join(s.Dir, "status.json"), append(data, '\n'))
}
