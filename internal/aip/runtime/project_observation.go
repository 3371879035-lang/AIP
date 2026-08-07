package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/observation"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/semantic"
)

const ProjectObservationVersion = "aip.project-observation/v1"

type ProjectObservationStart struct {
	ID                 string                     `yaml:"id" json:"id"`
	Target             semantic.InteractionTarget `yaml:"target" json:"target"`
	Executable         string                     `yaml:"executable" json:"executable"`
	Args               []string                   `yaml:"args" json:"args,omitempty"`
	EvidencePaths      []string                   `yaml:"evidence_paths" json:"evidence_paths,omitempty"`
	Env                map[string]string          `yaml:"env" json:"env,omitempty"`
	WorkingDirectory   string                     `yaml:"working_directory" json:"working_directory,omitempty"`
	BaseURL            string                     `yaml:"base_url" json:"base_url,omitempty"`
	ReadyTimeoutMillis int                        `yaml:"ready_timeout_millis" json:"ready_timeout_millis,omitempty"`
}

type ProjectObservationConfig struct {
	Version string                    `yaml:"version" json:"version"`
	Starts  []ProjectObservationStart `yaml:"observation_starts" json:"observation_starts"`
}

func LoadProjectObservationConfig(root string) (ProjectObservationConfig, map[string]observation.StartSpec, error) {
	path := filepath.Join(root, ".aip", "project.yaml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ProjectObservationConfig{}, nil, nil
	}
	if err != nil {
		return ProjectObservationConfig{}, nil, err
	}
	if !bytes.Equal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), data) {
		return ProjectObservationConfig{}, nil, errors.New(".aip/project.yaml must be UTF-8 without BOM")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var config ProjectObservationConfig
	if err := decoder.Decode(&config); err != nil {
		return ProjectObservationConfig{}, nil, fmt.Errorf("invalid .aip/project.yaml: %w", err)
	}
	config.Version = strings.TrimSpace(config.Version)
	if config.Version != ProjectObservationVersion {
		return ProjectObservationConfig{}, nil, fmt.Errorf("unsupported project observation version %q", config.Version)
	}
	starts := make(map[string]observation.StartSpec, len(config.Starts))
	for i := range config.Starts {
		item := &config.Starts[i]
		item.ID = strings.TrimSpace(item.ID)
		item.Executable = strings.TrimSpace(item.Executable)
		item.WorkingDirectory = strings.TrimSpace(item.WorkingDirectory)
		item.BaseURL = strings.TrimSpace(item.BaseURL)
		item.EvidencePaths = contract.NormalizeStrings(item.EvidencePaths)
		if item.ID == "" || item.Executable == "" {
			return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %d requires id and executable", i+1)
		}
		if _, duplicate := starts[item.ID]; duplicate {
			return ProjectObservationConfig{}, nil, fmt.Errorf("duplicate observation start %q", item.ID)
		}
		if item.Target != semantic.TargetWeb && item.Target != semantic.TargetWindows {
			return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q has unsupported target %q", item.ID, item.Target)
		}
		if filepath.IsAbs(item.WorkingDirectory) || item.WorkingDirectory == ".." || strings.HasPrefix(filepath.Clean(item.WorkingDirectory), ".."+string(filepath.Separator)) {
			return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q working directory escapes the project", item.ID)
		}
		for _, evidencePath := range item.EvidencePaths {
			if filepath.IsAbs(evidencePath) || isProtectedPath(evidencePath) {
				return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q has unsafe evidence path %q", item.ID, evidencePath)
			}
			resolved, resolveErr := resolveInside(root, evidencePath)
			if resolveErr != nil {
				return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q has unsafe evidence path %q: %w", item.ID, evidencePath, resolveErr)
			}
			info, statErr := os.Stat(resolved)
			if statErr != nil || !info.Mode().IsRegular() {
				return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q evidence path %q is not a regular project file", item.ID, evidencePath)
			}
		}
		for key := range item.Env {
			lower := strings.ToLower(key)
			if strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "password") || strings.Contains(lower, "api_key") {
				return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q may not store secret environment values", item.ID)
			}
		}
		start := observation.StartSpec{
			CommandID: item.ID, Executable: item.Executable, Args: append([]string(nil), item.Args...),
			EvidencePaths: append([]string(nil), item.EvidencePaths...),
			Env:           item.Env, WorkingDirectory: item.WorkingDirectory, BaseURL: item.BaseURL,
			ReadyTimeoutMillis: item.ReadyTimeoutMillis,
		}
		if err := observation.ValidateRequest(observation.Request{
			WorkspaceRoot: root, ArtifactsDir: filepath.Join(root, ".aip", "evidence"),
			Plan:  semantic.ObservationPlan{ID: "config-" + item.ID, Target: item.Target, StartCommandID: item.ID},
			Start: start,
		}); err != nil {
			return ProjectObservationConfig{}, nil, fmt.Errorf("observation start %q is unsafe: %w", item.ID, err)
		}
		if item.Target == semantic.TargetWindows && item.BaseURL != "" {
			return ProjectObservationConfig{}, nil, fmt.Errorf("windows observation start %q cannot declare a URL", item.ID)
		}
		starts[item.ID] = start
	}
	sort.Slice(config.Starts, func(i, j int) bool { return config.Starts[i].ID < config.Starts[j].ID })
	return config, starts, nil
}

func AttachObservationCommands(discovery *Discovery, starts map[string]observation.StartSpec) error {
	if discovery == nil || len(starts) == 0 {
		return nil
	}
	snapshotPaths := make(map[string]bool, len(discovery.Snapshot.Files))
	for _, file := range discovery.Snapshot.Files {
		snapshotPaths[filepath.ToSlash(file.Path)] = true
	}
	for id := range starts {
		discovery.Trusted.Commands = append(discovery.Trusted.Commands, scope.TrustedCommand{ID: id, Command: "runtime-observation:" + id})
		discovery.Candidate.CommandIDs = append(discovery.Candidate.CommandIDs, id)
		discovery.Candidate.EvidenceRefs = append(discovery.Candidate.EvidenceRefs, ".aip/project.yaml#"+id)
		for _, evidencePath := range starts[id].EvidencePaths {
			normalized := filepath.ToSlash(filepath.Clean(evidencePath))
			if !snapshotPaths[normalized] || isProtectedPath(normalized) {
				return fmt.Errorf("observation evidence path %q is not trusted by the inspected snapshot", evidencePath)
			}
			discovery.Trusted.ReadPaths = append(discovery.Trusted.ReadPaths, normalized)
			discovery.Candidate.ReadPaths = append(discovery.Candidate.ReadPaths, normalized)
			discovery.Candidate.EvidenceRefs = append(discovery.Candidate.EvidenceRefs, normalized)
			discovery.EvidencePaths = append(discovery.EvidencePaths, normalized)
		}
	}
	discovery.Trusted.ReadPaths = contract.NormalizeStrings(discovery.Trusted.ReadPaths)
	discovery.Candidate.ReadPaths = contract.NormalizeStrings(discovery.Candidate.ReadPaths)
	discovery.Candidate.CommandIDs = contract.NormalizeStrings(discovery.Candidate.CommandIDs)
	discovery.Candidate.EvidenceRefs = contract.NormalizeStrings(discovery.Candidate.EvidenceRefs)
	discovery.EvidencePaths = contract.NormalizeStrings(discovery.EvidencePaths)
	sort.Slice(discovery.Trusted.Commands, func(i, j int) bool { return discovery.Trusted.Commands[i].ID < discovery.Trusted.Commands[j].ID })
	return nil
}

func RequestNeedsRuntimeObservation(request string) bool {
	lower := stripNegatedObservationClauses(strings.ToLower(request))
	for _, marker := range []string{
		"web", "website", "page", "button", "form", "login", "ui", "window", "windows", "winforms", "wpf", "electron",
	} {
		if containsASCIIWord(lower, marker) {
			return true
		}
	}
	// The legacy phrase list below also covers Chinese UI terms. Remove ASCII
	// words first so short English markers cannot match inside ordinary words
	// such as "build" or "information".
	lower = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			return -1
		}
		return r
	}, lower)
	for _, marker := range []string{
		"web", "website", "page", "button", "form", "login", "ui", "window", "winforms", "wpf", "electron",
		"页面", "网页", "按钮", "点击", "表单", "登录", "界面", "窗口", "桌面程序", "实时效果",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func stripNegatedObservationClauses(value string) string {
	clauses := strings.FieldsFunc(value, func(r rune) bool {
		switch r {
		case '.', ';', '!', '?', '\n', '\r', '。', '；', '！', '？':
			return true
		default:
			return false
		}
	})
	kept := make([]string, 0, len(clauses))
	for _, clause := range clauses {
		negated := false
		for _, marker := range []string{
			"no ", "without ", "do not ", "don't ", "must not ", "never ",
			"不要", "不做", "不需要", "禁止", "不得", "不能",
		} {
			if strings.Contains(clause, marker) {
				negated = true
				break
			}
		}
		negated = negated && explicitlyNegatesObservation(clause)
		if !negated {
			kept = append(kept, clause)
		}
	}
	return strings.Join(kept, " ")
}

func explicitlyNegatesObservation(clause string) bool {
	markers := []string{"web", "website", "page", "button", "form", "login", "ui", "window", "windows", "winforms", "wpf", "electron"}
	for _, negation := range []string{"no ", "without ", "do not ", "don't ", "must not ", "never "} {
		position := strings.LastIndex(clause, negation)
		if position < 0 {
			continue
		}
		tail := clause[position+len(negation):]
		for _, marker := range markers {
			if containsASCIIWord(tail, marker) {
				return true
			}
		}
	}
	// Preserve the previous conservative behavior for non-ASCII requests until
	// their explicit-negation grammar is represented without lossy decoding.
	return strings.IndexFunc(clause, func(r rune) bool { return r > 127 }) >= 0
}

func containsASCIIWord(value, target string) bool {
	for _, word := range strings.FieldsFunc(value, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_')
	}) {
		if word == target {
			return true
		}
	}
	return false
}

// PreflightObservationCapabilities checks pinned observer binaries before any
// model-backed verifier is allowed to spend a token.
func PreflightObservationCapabilities(ctx context.Context, workspaceRoot, artifactsDir string, starts map[string]observation.StartSpec, observers map[semantic.InteractionTarget]observation.RuntimeObserver) error {
	request := AcceptancePreparationRequest{Workspace: Workspace{Root: workspaceRoot}, ArtifactsDir: artifactsDir, ObservationStarts: starts, Observers: observers}
	return preflightAcceptanceObservers(ctx, request)
}
