package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"reasonix/internal/tool"
)

// rememberTool lets the model persist a durable fact to the auto-memory store.
// It is stateful (bound to one project's Store), so boot constructs it and adds
// it to the registry — the same pattern as the task tool — rather than
// self-registering as a stateless built-in.
type rememberTool struct{ store Store }

type rememberRequest struct {
	ID               string `json:"id"`
	ExpectedRevision int    `json:"expected_revision"`
	Name             string `json:"name"`
	Title            string `json:"title"`
	Description      string `json:"description"`
	Type             string `json:"type"`
	Scope            string `json:"scope"`
	Body             string `json:"body"`
}

// NewRememberTool returns the `remember` tool bound to store. A zero/disabled
// store yields a tool that reports the store is unavailable rather than silently
// dropping saves.
func NewRememberTool(store Store) tool.Tool { return rememberTool{store: store} }

func (rememberTool) Name() string { return "remember" }

func (rememberTool) Description() string {
	return "Save or update a fact the user wants remembered beyond this conversation, not the current task. " +
		"Check memory first to avoid duplicates. Use project scope unless the user requests sharing across projects. " +
		"For feedback, retain the user's own words and scope, not inferred reasons or exceptions."
}

func (rememberTool) Schema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"id": {"type": "string", "description": "Stable id for updating a recalled fact."},
			"expected_revision": {"type": "integer", "minimum": 1, "description": "Recalled revision; rejects stale updates."},
			"name": {"type": "string", "description": "Recalled project/name.md or global/name.md reference to update, or new slug. Omit to derive from description."},
			"title": {"type": "string", "description": "Index label; defaults to name."},
			"description": {"type": "string", "description": "Specific one-line index summary."},
			"type": {"type": "string", "enum": ["user", "feedback", "lesson", "project", "reference"], "description": "Use lesson for a reusable experience the user wants saved. Describe when it applies and a discriminating check, not project-specific details or a standing rule."},
			"scope": {"type": "string", "enum": ["project", "global"], "description": "Omit to preserve existing scope or default new facts to project."},
			"body": {"type": "string", "description": "Only the durable fact or preference. Preserve explicit limits and exact wording."}
		},
		"required": ["description", "body"]
	}`)
}

func (t rememberTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	in, err := parseRememberRequest(args)
	if err != nil {
		return "", err
	}
	if in.Description == "" || in.Body == "" {
		return "", fmt.Errorf("description and body are required")
	}
	if NormalizeType(in.Type) == TypeLesson && rememberRequestSensitive(in) {
		return "", fmt.Errorf("omit private details before saving a reusable lesson")
	}
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope != "" && scope != string(FactScopeProject) && scope != string(FactScopeGlobal) {
		return "", fmt.Errorf("scope must be one of project, global")
	}
	factScope := FactScope(scope)
	name := rememberRequestName(in)
	autoCreate := ClaimAutoMemoryWriteFromContext(ctx, args)
	result, err := t.store.SaveWithOptions(Memory{
		ID:          in.ID,
		Name:        name,
		Title:       in.Title,
		Description: in.Description,
		Type:        NormalizeType(in.Type),
		Scope:       factScope,
		Body:        in.Body,
	}, SaveOptions{
		ExpectedRevision:        in.ExpectedRevision,
		RequireExpectedRevision: in.ExpectedRevision > 0,
		RequireCreate:           autoCreate,
	})
	if err != nil {
		return "", err
	}
	path := result.Path
	if saved, ok := loadMemory(path); ok && saved.Scope != "" {
		factScope = NormalizeFactScope(string(saved.Scope))
	} else {
		factScope = t.store.scopeForPath(path)
	}
	if q, ok := QueueFromContext(ctx); ok {
		q.QueueMemory("Saved memory \"" + result.Memory.Name + "\" (" + string(factScope) + "): " + oneLine(result.Memory.Description) + "\n" + strings.TrimSpace(result.Memory.Body))
	}
	return fmt.Sprintf("Saved memory id=%s revision=%d (%s background) as %s (it applies now and its derived index loads automatically in future sessions).", result.Memory.ID, result.Memory.Revision, factScope, providerMemoryReference(result.Memory)), nil
}

func (rememberTool) ReadOnly() bool { return false }

func parseRememberRequest(args json.RawMessage) (rememberRequest, error) {
	var in rememberRequest
	if err := json.Unmarshal(args, &in); err != nil {
		return rememberRequest{}, fmt.Errorf("invalid arguments: %w", err)
	}
	return in, nil
}

func rememberRequestName(in rememberRequest) string {
	if name := strings.TrimSpace(in.Name); name != "" {
		return name
	}
	name := ""
	if in.ID == "" {
		name = in.Title
	}
	if name == "" && in.ID == "" {
		name = in.Description
	}
	return slug(name)
}
