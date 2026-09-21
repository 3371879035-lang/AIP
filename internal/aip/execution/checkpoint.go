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

// This is a bounded observation of tool boundaries, not a sandbox or a claim
// about edits/checks performed inside one opaque shell command.
func reviewCheckpoints(ctx context.Context, request Request, facts *eventFacts) func(context.Context) (string, error) {
	if request.Review == nil {
		return nil
	}
	warn := func() {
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
		return nil
	}
	disabled := false
	return func(ctx context.Context) (string, error) {
		if disabled {
			return "", nil
		}
		var failure *Fact
		for i := len(facts.facts) - 1; i >= 0; i-- {
			if facts.facts[i].ToolResult != nil {
				if facts.facts[i].ToolResult.Error != "" {
					failure = &facts.facts[i]
				}
				break
			}
		}
		if failure == nil {
			return "", nil
		}
		current, err := observeFiles(ctx, request, gate)
		if err != nil {
			disabled = true
			warn()
			return "", nil
		}
		changes := observedChanges(request.Workspace, previous, current)
		previous = current
		if len(changes) == 0 {
			return "", nil
		}
		return request.Review(ctx, append(changes, *failure))
	}
}

func observeFiles(ctx context.Context, request Request, gate *authority.Gate) (map[string]string, error) {
	root, err := os.OpenRoot(request.Workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := make(map[string]string)
	bytesLeft, entriesLeft := int64(16<<20), 20000
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entriesLeft--
		if entriesLeft < 0 {
			return fmt.Errorf("repair observation entry budget exceeded")
		}
		if entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		absolute := filepath.Join(request.Workspace, filepath.FromSlash(path))
		if !request.Authority.AllowsWritePath(absolute) {
			return nil
		}
		args, _ := json.Marshal(map[string]string{"path": absolute})
		if allowed, _, err := gate.Check(ctx, "read_file", args, true); err != nil || !allowed {
			return nil
		}
		file, err := root.Open(path)
		if err != nil {
			return err
		}
		content, readErr := io.ReadAll(io.LimitReader(file, min(bytesLeft, 1<<20)+1))
		file.Close()
		bytesLeft -= int64(len(content))
		if readErr != nil {
			return readErr
		}
		if bytesLeft < 0 || len(content) > 1<<20 {
			return fmt.Errorf("repair observation content budget exceeded")
		}
		files[path] = string(content)
		return nil
	})
	return files, err
}

func observedChanges(workspace string, before, after map[string]string) []Fact {
	paths := make([]string, 0, len(before)+len(after))
	for path := range before {
		paths = append(paths, path)
	}
	for path := range after {
		if _, exists := before[path]; !exists {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	var result []Fact
	for _, path := range paths {
		old, existed := before[path]
		next, exists := after[path]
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
		result = append(result, NewFileChangeFact(filepath.Join(workspace, filepath.FromSlash(path)), text))
	}
	return result
}
