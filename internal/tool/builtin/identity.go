package builtin

import (
	"context"
	"encoding/json"

	"reasonix/internal/diff"
	"reasonix/internal/proc"
	"reasonix/internal/tool"
)

type identityFileTool struct {
	tool.Tool
	token uintptr
}

func (t *identityFileTool) Execute(ctx context.Context, args json.RawMessage) (out string, err error) {
	err = proc.RunAs(ctx, t.token, func(ctx context.Context) error {
		out, err = t.Tool.Execute(ctx, args)
		return err
	})
	return out, err
}

type identityPreviewTool struct {
	*identityFileTool
	preview tool.Previewer
}

func (t *identityPreviewTool) Preview(args json.RawMessage) (change diff.Change, err error) {
	err = proc.RunAs(context.Background(), t.token, func(context.Context) error {
		change, err = t.preview.Preview(args)
		return err
	})
	return change, err
}

// Preserve the original tool's optional contracts, including approval previews
// and output geometry. This replaces Host file I/O, not Authority decisions.
func bindFileIdentity(candidate tool.Tool, token uintptr) tool.Tool {
	if token == 0 {
		return candidate
	}
	base := &identityFileTool{Tool: candidate, token: token}
	hint, hasHint := candidate.(tool.SnipHinter)
	if preview, ok := candidate.(tool.Previewer); ok {
		bound := &identityPreviewTool{identityFileTool: base, preview: preview}
		if hasHint {
			return struct {
				*identityPreviewTool
				tool.SnipHinter
			}{bound, hint}
		}
		return bound
	}
	if hasHint {
		return struct {
			*identityFileTool
			tool.SnipHinter
		}{base, hint}
	}
	return base
}
