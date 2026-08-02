package builtin

import "context"

// IndexSymbol is the stable, read-only projection of the built-in code index.
// AIP reuses this projection instead of maintaining a second parser.
type IndexSymbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Parent    string `json:"parent,omitempty"`
	Signature string `json:"signature,omitempty"`
}

func CollectIndexSymbols(ctx context.Context, root string) ([]IndexSymbol, error) {
	items, _, err := (codeIndex{workDir: root}).collect(ctx, root, 0, false)
	if err != nil {
		return nil, err
	}
	out := make([]IndexSymbol, 0, len(items))
	for _, item := range items {
		out = append(out, IndexSymbol{Name: item.Name, Kind: item.Kind, File: item.File, Line: item.Line, Parent: item.Parent, Signature: item.Signature})
	}
	return out, nil
}
