package native

import (
	"context"
	"encoding/json"
	"fmt"

	"reasonix/internal/plugin"
	"reasonix/internal/tool"
)

// pluginTool is only the existing MCP catalog's transport representation.
// The original implementation remains in the worker and AIP's Gate binds it.
type pluginTool struct {
	NameValue, DescriptionValue   string
	SchemaValue                   json.RawMessage
	ReadOnlyValue                 bool
	Server, Raw, Visible, Package string
	Authorized, Destructive       bool
}

func (t pluginTool) Name() string               { return t.NameValue }
func (t pluginTool) Description() string        { return t.DescriptionValue }
func (t pluginTool) Schema() json.RawMessage    { return t.SchemaValue }
func (t pluginTool) ReadOnly() bool             { return t.ReadOnlyValue }
func (t pluginTool) MCPServerName() string      { return t.Server }
func (t pluginTool) MCPRawToolName() string     { return t.Raw }
func (t pluginTool) MCPVisibleToolName() string { return t.Visible }
func (t pluginTool) MCPPackageName() string     { return t.Package }
func (t pluginTool) MCPServerAuthorized() bool  { return t.Authorized }
func (t pluginTool) MCPDestructiveHint() bool   { return t.Destructive }
func (t pluginTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", fmt.Errorf("MCP catalog metadata is not an execution implementation")
}

type boundPlugin struct {
	*remoteTool
	pluginTool
}

func (t *boundPlugin) Name() string            { return t.pluginTool.Name() }
func (t *boundPlugin) Description() string     { return t.pluginTool.Description() }
func (t *boundPlugin) Schema() json.RawMessage { return t.pluginTool.Schema() }
func (t *boundPlugin) ReadOnly() bool          { return t.pluginTool.ReadOnly() }
func (t *boundPlugin) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	return t.remoteTool.Execute(ctx, args)
}

func (c *client) connectPlugin(ctx context.Context, spec plugin.Spec) ([]tool.Tool, error) {
	raw, err := c.conn.Request(ctx, "connect-plugin", spec)
	if err != nil {
		return nil, err
	}
	var catalog []pluginTool
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, err
	}
	result := make([]tool.Tool, 0, len(catalog))
	for _, info := range catalog {
		result = append(result, &boundPlugin{remoteTool: &remoteTool{Tool: info, client: c}, pluginTool: info})
	}
	return result, nil
}
