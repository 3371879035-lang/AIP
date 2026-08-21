package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const runJournalVersion = "aip.run-journal/v1"

var ErrNoRunCommit = errors.New("run journal has no commit")

// RunSnapshot is the complete durable state owned by GraphRunner. Other AIP
// status files and reports are projections of this snapshot.
type RunSnapshot struct {
	Version   string        `json:"version"`
	Sequence  uint64        `json:"sequence"`
	Graph     GraphInstance `json:"graph"`
	Terminal  bool          `json:"terminal"`
	StateHash string        `json:"state_hash"`
}

// NodeInvocation identifies one deterministic node call within a graph
// revision. Its input hash is used to reuse completed parallel work on resume.
type NodeInvocation struct {
	NodeID    string `json:"node_id"`
	Iteration int    `json:"iteration"`
	InputHash string `json:"input_hash"`
}

// NodeOutcome is the immutable result returned by a node handler.
type NodeOutcome struct {
	Receipt NodeReceipt `json:"receipt"`
	Error   string      `json:"error,omitempty"`
}

// NodeWrite records one completed node invocation before the containing
// super-step is committed.
type NodeWrite struct {
	Version    string         `json:"version"`
	Invocation NodeInvocation `json:"invocation"`
	Outcome    NodeOutcome    `json:"outcome"`
	CreatedAt  time.Time      `json:"created_at"`
	Hash       string         `json:"hash"`
}

// RunCommit atomically advances the graph by one super-step. The previous
// hash makes truncated or rewritten histories detectable during recovery.
type RunCommit struct {
	Version      string      `json:"version"`
	Sequence     uint64      `json:"sequence"`
	PreviousHash string      `json:"previous_hash,omitempty"`
	Snapshot     RunSnapshot `json:"snapshot"`
	Writes       []NodeWrite `json:"writes,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
	Hash         string      `json:"hash"`
}

type RunJournal interface {
	Commit(context.Context, RunSnapshot, []NodeWrite) (RunCommit, error)
	Load(context.Context) (RunCommit, error)
}

// FileRunJournal stores each commit in a separate atomically-renamed file.
// There is deliberately no mutable head file: recovery validates the whole
// ordered hash chain and selects the last complete commit.
type FileRunJournal struct {
	dir string
	mu  sync.Mutex
}

func NewFileRunJournal(dir string) *FileRunJournal {
	return &FileRunJournal{dir: filepath.Clean(dir)}
}

func (j *FileRunJournal) Commit(ctx context.Context, snapshot RunSnapshot, writes []NodeWrite) (RunCommit, error) {
	if err := ctx.Err(); err != nil {
		return RunCommit{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	last, err := j.loadLocked(ctx)
	if err != nil && !errors.Is(err, ErrNoRunCommit) {
		return RunCommit{}, err
	}
	sequence := uint64(1)
	previousHash := ""
	if err == nil {
		sequence = last.Sequence + 1
		previousHash = last.Hash
	}

	snapshot.Version = runJournalVersion
	snapshot.Sequence = sequence
	if err := refreshInstanceHash(&snapshot.Graph); err != nil {
		return RunCommit{}, fmt.Errorf("refresh graph hash: %w", err)
	}
	snapshot.Terminal = allTerminal(snapshot.Graph)
	snapshot.StateHash, err = HashJSON(snapshot.Graph)
	if err != nil {
		return RunCommit{}, fmt.Errorf("hash run snapshot: %w", err)
	}
	for index := range writes {
		writes[index], err = normalizeNodeWrite(writes[index])
		if err != nil {
			return RunCommit{}, err
		}
	}

	commit := RunCommit{
		Version:      runJournalVersion,
		Sequence:     sequence,
		PreviousHash: previousHash,
		Snapshot:     snapshot,
		Writes:       append([]NodeWrite(nil), writes...),
		CreatedAt:    time.Now().UTC(),
	}
	commit.Hash, err = hashRunCommit(commit)
	if err != nil {
		return RunCommit{}, err
	}
	if err := os.MkdirAll(j.dir, 0o755); err != nil {
		return RunCommit{}, fmt.Errorf("create run journal: %w", err)
	}
	name := fmt.Sprintf("%020d-%s.json", commit.Sequence, commit.Hash[:16])
	if err := writeJSONAtomic(filepath.Join(j.dir, name), commit); err != nil {
		return RunCommit{}, fmt.Errorf("write run commit %d: %w", commit.Sequence, err)
	}
	return commit, nil
}

func (j *FileRunJournal) Load(ctx context.Context) (RunCommit, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.loadLocked(ctx)
}

func (j *FileRunJournal) loadLocked(ctx context.Context) (RunCommit, error) {
	if err := ctx.Err(); err != nil {
		return RunCommit{}, err
	}
	entries, err := os.ReadDir(j.dir)
	if errors.Is(err, os.ErrNotExist) {
		return RunCommit{}, ErrNoRunCommit
	}
	if err != nil {
		return RunCommit{}, fmt.Errorf("read run journal: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return RunCommit{}, ErrNoRunCommit
	}
	sort.Strings(names)
	var previous RunCommit
	for index, name := range names {
		if err := ctx.Err(); err != nil {
			return RunCommit{}, err
		}
		data, err := os.ReadFile(filepath.Join(j.dir, name))
		if err != nil {
			return RunCommit{}, fmt.Errorf("read run commit %q: %w", name, err)
		}
		var commit RunCommit
		if err := json.Unmarshal(data, &commit); err != nil {
			return RunCommit{}, fmt.Errorf("decode run commit %q: %w", name, err)
		}
		if err := validateRunCommit(commit, previous, uint64(index+1)); err != nil {
			return RunCommit{}, fmt.Errorf("validate run commit %q: %w", name, err)
		}
		previous = commit
	}
	return previous, nil
}

func normalizeNodeWrite(write NodeWrite) (NodeWrite, error) {
	write.Version = runJournalVersion
	if write.CreatedAt.IsZero() {
		write.CreatedAt = time.Now().UTC()
	}
	write.Hash = ""
	hash, err := HashJSON(write)
	if err != nil {
		return NodeWrite{}, fmt.Errorf("hash node write: %w", err)
	}
	write.Hash = hash
	return write, nil
}

func validateNodeWrite(write NodeWrite) error {
	if write.Version != runJournalVersion {
		return fmt.Errorf("unsupported node write version %q", write.Version)
	}
	want := write.Hash
	write.Hash = ""
	got, err := HashJSON(write)
	if err != nil {
		return err
	}
	if want == "" || want != got {
		return errors.New("node write hash mismatch")
	}
	return nil
}

func hashRunCommit(commit RunCommit) (string, error) {
	commit.Hash = ""
	return HashJSON(commit)
}

func validateRunCommit(commit, previous RunCommit, expectedSequence uint64) error {
	if commit.Version != runJournalVersion || commit.Snapshot.Version != runJournalVersion {
		return fmt.Errorf("unsupported journal version %q", commit.Version)
	}
	if commit.Sequence != expectedSequence || commit.Snapshot.Sequence != commit.Sequence {
		return fmt.Errorf("unexpected sequence %d", commit.Sequence)
	}
	if expectedSequence == 1 {
		if commit.PreviousHash != "" {
			return errors.New("first commit has previous hash")
		}
	} else if commit.PreviousHash != previous.Hash {
		return errors.New("previous commit hash mismatch")
	}
	for _, write := range commit.Writes {
		if err := validateNodeWrite(write); err != nil {
			return err
		}
	}
	graphHash, err := HashJSON(commit.Snapshot.Graph)
	if err != nil {
		return err
	}
	if graphHash != commit.Snapshot.StateHash {
		return errors.New("snapshot state hash mismatch")
	}
	want := commit.Hash
	got, err := hashRunCommit(commit)
	if err != nil {
		return err
	}
	if want == "" || want != got {
		return errors.New("run commit hash mismatch")
	}
	return nil
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".run-commit-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
