package runtime

import (
	"errors"
	"os"
	"path/filepath"
	"sort"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
)

func buildTargetLifecycle(root string, scope contract.ScopeProposal) ([]graph.TargetLifecycle, error) {
	seen := map[string]bool{}
	values := make([]graph.TargetLifecycle, 0, len(scope.WritePaths)+len(scope.CreatePaths))
	for _, path := range contract.NormalizeStrings(scope.WritePaths) {
		path = filepath.ToSlash(filepath.Clean(path))
		if seen[path] {
			continue
		}
		seen[path] = true
		exists, err := pathExists(root, path)
		if err != nil {
			return nil, err
		}
		status := graph.TargetExistingAtBaseline
		if !exists {
			status = graph.TargetEnvironmentUnavailable
		}
		values = append(values, graph.TargetLifecycle{Path: path, Kind: graph.TargetExistingModify, BaselineStatus: status, CurrentStatus: status, EvidenceIDs: []string{"source-snapshot", "scope-approval"}})
	}
	for _, path := range contract.NormalizeStrings(scope.CreatePaths) {
		path = filepath.ToSlash(filepath.Clean(path))
		if seen[path] {
			continue
		}
		seen[path] = true
		exists, err := pathExists(root, path)
		if err != nil {
			return nil, err
		}
		status := graph.TargetExpectedAbsentAtBaseline
		if exists {
			status = graph.TargetExistingAtBaseline
		}
		values = append(values, graph.TargetLifecycle{Path: path, Kind: graph.TargetExpectedCreate, BaselineStatus: status, CurrentStatus: status, EvidenceIDs: []string{"source-snapshot", "scope-approval"}})
	}
	sort.Slice(values, func(i, j int) bool { return values[i].Path < values[j].Path })
	return values, nil
}

func updateTargetLifecycle(root string, baseline []graph.TargetLifecycle, checkpoints *graph.CandidateCheckpointStore) ([]graph.TargetLifecycle, error) {
	previous := map[string]graph.TargetLifecycle{}
	if checkpoint, ok := checkpoints.Current(); ok {
		for _, item := range checkpoint.TargetLifecycle {
			previous[item.Path] = item
		}
	}
	result := append([]graph.TargetLifecycle(nil), baseline...)
	for index := range result {
		exists, err := pathExists(root, result[index].Path)
		if err != nil {
			return nil, err
		}
		if exists {
			result[index].CurrentStatus = graph.TargetCandidatePresent
			continue
		}
		if prior, ok := previous[result[index].Path]; ok && prior.CurrentStatus == graph.TargetCandidatePresent {
			result[index].CurrentStatus = graph.TargetCandidateDisappeared
			continue
		}
		switch result[index].Kind {
		case graph.TargetExpectedCreate:
			result[index].CurrentStatus = graph.TargetCreationMissingAfterBuilder
		default:
			result[index].CurrentStatus = graph.TargetExistingRegression
		}
	}
	return result, nil
}

func pathExists(root, path string) (bool, error) {
	full, err := resolveInside(root, path)
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
