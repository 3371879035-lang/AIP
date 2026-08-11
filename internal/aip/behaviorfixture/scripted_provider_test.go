package behaviorfixture

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/provider"
)

func TestScriptedProviderKeepsRoleOutputsStructured(t *testing.T) {
	descriptor := webDefinition(4319)
	_, backend := NewScriptedFactory(descriptor)
	tests := []struct {
		prompt string
		want   string
	}{
		{"You are the AIP intent aligner", `"requirements"`},
		{"You are the independent AIP pre-work Reflector", `"forecast"`},
		{"You are the independent AIP post-work Reflector", `"verification-receipt.json"`},
		{"You are the independent AIP Verifier", `"interaction_cases"`},
		{"You are performing one constrained AIP Verifier contract/format repair", `"requirement_ids":["req-001"]`},
		{"You are the AIP L2 method planner", `"assurance":"A1"`},
		{"You are the independent AIP Checker", `"verdict":"pass"`},
	}
	for _, test := range tests {
		stream, err := backend.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: test.prompt}}})
		if err != nil {
			t.Fatal(err)
		}
		first := <-stream
		if first.Type != provider.ChunkText || !strings.Contains(first.Text, test.want) {
			t.Fatalf("prompt %q output = %+v", test.prompt, first)
		}
	}
}

func TestScriptedBuilderUsesOneScopedEditThenStopsClaimingEvidence(t *testing.T) {
	descriptor := windowsDefinition()
	_, backend := NewScriptedFactory(descriptor)
	stream, err := backend.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "Frozen Builder Context View"}}})
	if err != nil {
		t.Fatal(err)
	}
	call := <-stream
	if call.Type != provider.ChunkToolCall || call.ToolCall == nil || call.ToolCall.Name != "edit_file" || !strings.Contains(call.ToolCall.Arguments, "Program.ps1") {
		t.Fatalf("builder call = %+v", call)
	}
	stream, err = backend.Stream(context.Background(), provider.Request{Messages: []provider.Message{
		{Role: provider.RoleUser, Content: "Frozen Builder Context View"},
		{Role: provider.RoleTool, ToolCallID: "scripted-edit", Content: "edited Program.ps1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	final := <-stream
	if final.Type != provider.ChunkText || strings.Contains(strings.ToLower(final.Text), "tests passed") {
		t.Fatalf("builder final claim = %+v", final)
	}
}

func TestScriptedBuilderIgnoresLocalOnlyRecoveryRecords(t *testing.T) {
	descriptor := webDefinition(4320)
	_, backend := NewScriptedFactory(descriptor)
	stream, err := backend.Stream(context.Background(), provider.Request{Messages: []provider.Message{
		{Role: provider.RoleUser, Content: "Frozen Worker Task View"},
		{Role: provider.RoleTool},
		{
			Role:       provider.RoleTool,
			Name:       provider.LocalOnlyToolName,
			ToolCallID: provider.LocalOnlyToolID,
			LocalOnly:  true,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	call := <-stream
	if call.Type != provider.ChunkToolCall || call.ToolCall == nil || call.ToolCall.Name != "edit_file" {
		t.Fatalf("local-only recovery record suppressed the builder edit: %+v", call)
	}
}
