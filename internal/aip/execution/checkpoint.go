package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"reasonix/internal/aip/authority"
	"reasonix/internal/diff"
	"reasonix/internal/event"
)

const NoticeRepairCoverage = "aip_repair_observation_incomplete"

type fileObservation struct {
	files    map[string]*string // nil means present but not observed, not deleted.
	complete bool               // Only a completed traversal can establish absence.
}

// This is a bounded observation of tool boundaries, not a sandbox or a claim
// about edits/checks performed inside one opaque shell command.
func reviewCheckpoints(ctx context.Context, request Request, facts *eventFacts) func(context.Context) (string, error) {
	if request.Review == nil {
		return nil
	}
	warned := false
	warn := func() {
		if warned {
			return
		}
		warned = true
		if request.Sink != nil {
			request.Sink.Emit(event.Event{Kind: event.Notice, Code: NoticeRepairCoverage, Level: event.LevelWarn, Text: "Repair observation is incomplete; repeated-repair checks are not guaranteed. Tools remain available."})
		}
	}
	// Observe through the same policy, without silently approving Ask rules.
	gate, err := authority.NewGate(request.Authority, facts.tools, request.Workspace, nil)
	if err != nil {
		warn()
		return nil
	}
	previous, err := observeFiles(ctx, request, gate)
	if err != nil {
		warn()
	}
	cursor := len(facts.facts)
	return func(ctx context.Context) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var failure *ToolResult
		for _, fact := range facts.facts[cursor:] {
			if result := fact.ToolResult; result != nil && result.Error != "" {
				failure = result
			}
		}
		cursor = len(facts.facts)
		if failure == nil {
			return "", nil
		}
		current, err := observeFiles(ctx, request, gate)
		if err != nil {
			warn()
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		changes := observedChanges(request.Workspace, previous, current)
		previous = current
		if len(changes) == 0 {
			return "", nil
		}
		checkpoint := RepairCheckpoint{Changes: changes, Failure: *failure, InterveningSuccess: facts.foregroundSucceeded}
		facts.foregroundSucceeded = false
		return request.Review(ctx, checkpoint)
	}
}

func observeFiles(ctx context.Context, request Request, gate *authority.Gate) (fileObservation, error) {
	observation := fileObservation{files: make(map[string]*string)}
	root, err := os.OpenRoot(request.Workspace)
	if err != nil {
		return observation, err
	}
	defer root.Close()
	var coverageErr error
	bytesLeft, entriesLeft := int64(16<<20), 20000
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err != nil {
			return err
		}
		entriesLeft--
		if entriesLeft < 0 {
			return fmt.Errorf("repair observation entry budget exceeded")
		}
		observation.files[path] = nil
		if entry.IsDir() {
			return nil
		}
		absolute := filepath.Join(request.Workspace, filepath.FromSlash(path))
		if !request.Authority.AllowsWritePath(absolute) {
			return nil
		}
		if !entry.Type().IsRegular() {
			coverageErr = fmt.Errorf("repair observation omitted a non-regular file")
			return nil
		}
		args, _ := json.Marshal(map[string]string{"path": absolute})
		if allowed, _, err := gate.Check(ctx, "read_file", args, true); err != nil || !allowed {
			coverageErr = fmt.Errorf("repair observation omitted an unapproved read")
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > min(bytesLeft, 1<<20) {
			coverageErr = fmt.Errorf("repair observation omitted unavailable or over-budget content")
			return nil
		}
		file, err := root.Open(path)
		if err != nil {
			coverageErr = err
			return nil
		}
		content, readErr := io.ReadAll(io.LimitReader(file, min(bytesLeft, 1<<20)+1))
		file.Close()
		bytesLeft -= int64(len(content))
		if readErr != nil || bytesLeft < 0 || len(content) > 1<<20 {
			coverageErr = fmt.Errorf("repair observation omitted incomplete content")
			return nil
		}
		text := string(content)
		observation.files[path] = &text
		return nil
	})
	observation.complete = err == nil
	if err != nil {
		return observation, err
	}
	return observation, coverageErr
}

func observedChanges(workspace string, before, after fileObservation) []FileChange {
	paths := make([]string, 0, len(before.files)+len(after.files))
	for path := range before.files {
		paths = append(paths, path)
	}
	for path := range after.files {
		if _, exists := before.files[path]; !exists {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	var result []FileChange
	for _, path := range paths {
		oldContent, existed := before.files[path]
		nextContent, exists := after.files[path]
		if (existed && oldContent == nil) || (exists && nextContent == nil) ||
			(!existed && !before.complete) || (!exists && !after.complete) {
			continue
		}
		var old, next string
		if existed {
			old = *oldContent
		}
		if exists {
			next = *nextContent
		}
		if old == next && existed == exists {
			continue
		}
		kind := diff.Modify
		if !existed {
			kind = diff.Create
		} else if !exists {
			kind = diff.Delete
		}
		change := diff.Build(path, old, next, kind)
		text := change.Diff
		if change.Binary || text == "" {
			text = fmt.Sprintf("%s: %s (content diff unavailable)", kind, path)
		}
		if kind == diff.Create {
			text = "new file mode\n" + text
		}
		result = append(result, fileChange(filepath.Join(workspace, filepath.FromSlash(path)), text))
	}
	return result
}
