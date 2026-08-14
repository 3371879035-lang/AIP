package native

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/shellparse"
)

const (
	bootstrapCreatePathsLabel = "AIP bootstrap create paths (exact):"
	bootstrapReadPathsLabel   = "AIP bootstrap read paths (exact):"
	bootstrapVerifyLabel      = "AIP bootstrap verification:"
	bootstrapSmokeVerifyLabel = "AIP bootstrap smoke verification:"
)

type bootstrapExperimentContract struct {
	CreatePaths []string
	ReadPaths   []string
	Commands    []aipruntime.CommandSpec
}

// bootstrapExperimentContractFromRequest permits a new, bounded experiment
// only when the requester names every created file and the verifier. It is not
// a directory wildcard: the regular scope and Harness still reject every path
// outside this exact allowlist.
func bootstrapExperimentContractFromRequest(request string) (bootstrapExperimentContract, bool, error) {
	values := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(request, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		for _, label := range []string{bootstrapCreatePathsLabel, bootstrapReadPathsLabel, bootstrapVerifyLabel, bootstrapSmokeVerifyLabel} {
			if strings.HasPrefix(line, label) {
				values[label] = strings.TrimSpace(strings.TrimPrefix(line, label))
			}
		}
	}
	if len(values) == 0 {
		return bootstrapExperimentContract{}, false, nil
	}
	if values[bootstrapCreatePathsLabel] == "" || values[bootstrapReadPathsLabel] == "" || values[bootstrapVerifyLabel] == "" {
		return bootstrapExperimentContract{}, true, errors.New("bootstrap experiment requires exact create paths, read paths, and verification command")
	}
	createPaths, err := bootstrapPaths(values[bootstrapCreatePathsLabel], false)
	if err != nil {
		return bootstrapExperimentContract{}, true, err
	}
	readPaths, err := bootstrapPaths(values[bootstrapReadPathsLabel], true)
	if err != nil {
		return bootstrapExperimentContract{}, true, err
	}
	static, err := shellparse.ParseStaticCommand(values[bootstrapVerifyLabel], shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) < 3 || static.Argv[0] != "python" || static.Argv[1] != "-m" || static.Argv[2] != "unittest" {
		return bootstrapExperimentContract{}, true, errors.New("bootstrap verification must be one static 'python -m unittest ...' command")
	}
	commands := []aipruntime.CommandSpec{{
		ID: "bootstrap-unittest", Command: values[bootstrapVerifyLabel], Timeout: 2 * time.Minute, EnforceSandbox: true,
	}}
	if rawSmoke := values[bootstrapSmokeVerifyLabel]; rawSmoke != "" {
		smoke, err := bootstrapSmokeCommand(rawSmoke, createPaths)
		if err != nil {
			return bootstrapExperimentContract{}, true, err
		}
		commands = append(commands, smoke)
	}
	return bootstrapExperimentContract{
		CreatePaths: createPaths,
		ReadPaths:   readPaths,
		Commands:    commands,
	}, true, nil
}

func bootstrapSmokeCommand(raw string, createPaths []string) (aipruntime.CommandSpec, error) {
	static, err := shellparse.ParseStaticCommand(raw, shellparse.StaticCommandPolicy{})
	if err != nil || len(static.Argv) != 2 || static.Argv[0] != "python" {
		return aipruntime.CommandSpec{}, errors.New("bootstrap smoke verification must be one static 'python <created-script.py>' command")
	}
	target := filepath.ToSlash(filepath.Clean(static.Argv[1]))
	if filepath.Ext(target) != ".py" || !slices.Contains(createPaths, target) {
		return aipruntime.CommandSpec{}, errors.New("bootstrap smoke verification script must be an exact bootstrap create path")
	}
	return aipruntime.CommandSpec{ID: "bootstrap-smoke", Command: strings.TrimSpace(raw), Timeout: 15 * time.Minute, EnforceSandbox: true}, nil
}

func bootstrapPaths(raw string, mustExist bool) ([]string, error) {
	parts := strings.Split(raw, ",")
	if len(parts) == 0 || len(parts) > 8 {
		return nil, errors.New("bootstrap experiment permits between one and eight exact paths")
	}
	paths := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		path := filepath.ToSlash(filepath.Clean(strings.TrimSpace(part)))
		if path == "." || strings.HasPrefix(path, "../") || strings.ContainsAny(path, "*?[]{}") {
			return nil, fmt.Errorf("bootstrap path must be an exact project-relative path: %q", part)
		}
		if !mustExist && !strings.HasPrefix(path, "experiments/") {
			return nil, fmt.Errorf("bootstrap create path must remain under experiments/: %q", part)
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".py" && ext != ".md" && ext != ".json" {
			return nil, fmt.Errorf("bootstrap path extension is not allowed: %q", path)
		}
		if _, exists := seen[path]; exists {
			return nil, fmt.Errorf("bootstrap path is duplicated: %q", path)
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
	}
	if mustExist && len(paths) == 0 {
		return nil, errors.New("bootstrap experiment needs at least one read path")
	}
	return contract.NormalizeStrings(paths), nil
}

func applyBootstrapVerificationContract(inspection aipruntime.ProjectInspection, request string) (aipruntime.ProjectInspection, error) {
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled {
		return inspection, err
	}
	inspection.Commands = append([]aipruntime.CommandSpec(nil), bootstrap.Commands...)
	return inspection, nil
}

func bootstrapExperimentDiscovery(inspection aipruntime.ProjectInspection, draft contract.IntentDraft) (aipruntime.Discovery, bool, error) {
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(draft.RawRequest)
	if err != nil || !enabled {
		return aipruntime.Discovery{}, enabled, err
	}
	known := make(map[string]struct{}, len(inspection.Snapshot.Files))
	for _, file := range inspection.Snapshot.Files {
		known[filepath.ToSlash(filepath.Clean(file.Path))] = struct{}{}
	}
	for _, path := range bootstrap.ReadPaths {
		if _, ok := known[path]; !ok {
			return aipruntime.Discovery{}, true, fmt.Errorf("bootstrap read path is not in the inspected platform: %s", path)
		}
	}
	for _, path := range bootstrap.CreatePaths {
		if _, exists := known[path]; exists {
			return aipruntime.Discovery{}, true, fmt.Errorf("bootstrap create path already exists: %s", path)
		}
		if _, err := os.Stat(filepath.Join(inspection.Root, filepath.FromSlash(path))); !os.IsNotExist(err) {
			return aipruntime.Discovery{}, true, fmt.Errorf("bootstrap create path is not new: %s", path)
		}
	}
	commands := append([]aipruntime.CommandSpec(nil), inspection.Commands...)
	if len(commands) != len(bootstrap.Commands) {
		return aipruntime.Discovery{}, true, errors.New("bootstrap inspection commands no longer match the frozen request")
	}
	expectedCommands := make(map[string]string, len(bootstrap.Commands))
	for _, command := range bootstrap.Commands {
		expectedCommands[command.ID] = command.Command
	}
	for _, command := range commands {
		if expectedCommands[command.ID] != command.Command {
			return aipruntime.Discovery{}, true, fmt.Errorf("bootstrap command %q changed after toolchain preflight", command.ID)
		}
		delete(expectedCommands, command.ID)
	}
	if len(expectedCommands) != 0 {
		return aipruntime.Discovery{}, true, errors.New("bootstrap inspection omitted a frozen verification command")
	}
	trustedCommands := make([]scope.TrustedCommand, 0, len(commands))
	commandIDs := make([]string, 0, len(commands))
	for _, command := range commands {
		trustedCommands = append(trustedCommands, scope.TrustedCommand{ID: command.ID, Command: command.Command})
		commandIDs = append(commandIDs, command.ID)
	}
	commandIDs = contract.NormalizeStrings(commandIDs)
	trusted := scope.TrustedContract{
		ProjectRoot: inspection.Root, SnapshotSHA256: inspection.Snapshot.SHA256,
		ReadPaths: bootstrap.ReadPaths, CreatePaths: bootstrap.CreatePaths,
		Commands:       trustedCommands,
		ProtectedPaths: []string{".git", ".env", ".aip", "node_modules"},
	}
	candidate := scope.Candidate{
		ID: "scope-bootstrap-experiment", ReadPaths: bootstrap.ReadPaths, CreatePaths: bootstrap.CreatePaths,
		CommandIDs: commandIDs, EvidenceRefs: append([]string{"snapshot:" + inspection.Snapshot.SHA256}, bootstrap.ReadPaths...),
	}
	return aipruntime.Discovery{Snapshot: inspection.Snapshot, Trusted: trusted, Candidate: candidate, Commands: commands, EvidencePaths: bootstrap.ReadPaths}, true, nil
}

// bootstrapScopeExplicitlyAuthorized recognizes the exact creation authority
// embedded in a validated bootstrap request. It is intentionally narrower than
// a normal approval: no existing writes, no extra command, no additional read
// path, and no blocked or high-risk proposal may be auto-approved.
func bootstrapScopeExplicitlyAuthorized(request string, proposal contract.ScopeProposal) bool {
	bootstrap, enabled, err := bootstrapExperimentContractFromRequest(request)
	if err != nil || !enabled || proposal.Risk == contract.ScopeHigh || len(proposal.BlockedReasons) != 0 {
		return false
	}
	if len(proposal.WritePaths) != 0 || !slices.Equal(proposal.ReadPaths, bootstrap.ReadPaths) || !slices.Equal(proposal.CreatePaths, bootstrap.CreatePaths) {
		return false
	}
	wantCommandIDs := make([]string, 0, len(bootstrap.Commands))
	for _, command := range bootstrap.Commands {
		wantCommandIDs = append(wantCommandIDs, command.ID)
	}
	return slices.Equal(contract.NormalizeStrings(proposal.CommandIDs), contract.NormalizeStrings(wantCommandIDs))
}
