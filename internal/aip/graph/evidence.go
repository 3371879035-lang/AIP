package graph

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type EvidenceKind string

const (
	EvidenceFact        EvidenceKind = "fact"
	EvidenceHypothesis  EvidenceKind = "hypothesis"
	EvidenceDecision    EvidenceKind = "decision"
	EvidenceAction      EvidenceKind = "action"
	EvidenceObservation EvidenceKind = "observation"
	EvidenceFailure     EvidenceKind = "failure"
	EvidenceRisk        EvidenceKind = "risk"
	EvidenceArtifact    EvidenceKind = "artifact"
)

type Evidence struct {
	ID        string            `json:"id"`
	Kind      EvidenceKind      `json:"kind"`
	Summary   string            `json:"summary"`
	Source    string            `json:"source"`
	Related   []string          `json:"related,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	Accepted  bool              `json:"accepted"`
	Metadata  map[string]string `json:"metadata,omitempty"`
}

type EvidenceDelta struct {
	Add    []Evidence          `json:"add,omitempty"`
	Relate map[string][]string `json:"relate,omitempty"`
}

type EvidenceGraph struct {
	mu    sync.RWMutex
	items map[string]Evidence
	order []string
}

func NewEvidenceGraph() *EvidenceGraph {
	return &EvidenceGraph{items: make(map[string]Evidence)}
}

func (g *EvidenceGraph) Add(item Evidence) error {
	if strings.TrimSpace(item.ID) == "" || item.Kind == "" || strings.TrimSpace(item.Summary) == "" {
		return errors.New("evidence requires id, kind and summary")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.items[item.ID]; exists {
		return fmt.Errorf("duplicate evidence %q", item.ID)
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now().UTC()
	}
	g.items[item.ID] = item
	g.order = append(g.order, item.ID)
	return nil
}

func (g *EvidenceGraph) Apply(delta EvidenceDelta) error {
	for _, item := range delta.Add {
		if err := g.Add(item); err != nil {
			return err
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for id, related := range delta.Relate {
		item, ok := g.items[id]
		if !ok {
			return fmt.Errorf("unknown evidence %q", id)
		}
		item.Related = append(item.Related, related...)
		sort.Strings(item.Related)
		g.items[id] = item
	}
	return nil
}

func (g *EvidenceGraph) List() []Evidence {
	g.mu.RLock()
	defer g.mu.RUnlock()
	result := make([]Evidence, 0, len(g.order))
	for _, id := range g.order {
		result = append(result, g.items[id])
	}
	return result
}

func (g *EvidenceGraph) WriteJSONL(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, item := range g.List() {
		if err := enc.Encode(item); err != nil {
			return err
		}
	}
	return nil
}

func ReadJSONL(r io.Reader) (*EvidenceGraph, error) {
	g := NewEvidenceGraph()
	s := bufio.NewScanner(r)
	for s.Scan() {
		var item Evidence
		if err := json.Unmarshal(s.Bytes(), &item); err != nil {
			return nil, err
		}
		if err := g.Add(item); err != nil {
			return nil, err
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *EvidenceGraph) MarkdownProjection() map[string]string {
	items := g.List()
	var decisions, review, memory strings.Builder
	decisions.WriteString("# Decisions\n\n")
	review.WriteString("# Evidence Review\n\n")
	memory.WriteString("# Project Memory Candidate\n\n")
	for _, item := range items {
		line := fmt.Sprintf("- `%s` **%s**: %s _(source: %s)_\n", item.ID, item.Kind, item.Summary, item.Source)
		switch item.Kind {
		case EvidenceDecision:
			decisions.WriteString(line)
		case EvidenceFailure, EvidenceRisk, EvidenceObservation:
			review.WriteString(line)
		case EvidenceFact, EvidenceArtifact:
			if item.Accepted {
				memory.WriteString(line)
			}
		}
	}
	return map[string]string{
		"decisions.md":                decisions.String(),
		"evidence-review.md":          review.String(),
		"project-memory-candidate.md": memory.String(),
	}
}

func (g *EvidenceGraph) WriteProjections(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, content := range g.MarkdownProjection() {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	var summary strings.Builder
	summary.WriteString("# Run Summary\n\n")
	summary.WriteString(fmt.Sprintf("Evidence records: %d\n\n", len(g.List())))
	for _, item := range g.List() {
		summary.WriteString(fmt.Sprintf("- `%s` %s\n", item.ID, item.Summary))
	}
	return os.WriteFile(filepath.Join(dir, "run-summary.md"), []byte(summary.String()), 0o644)
}
