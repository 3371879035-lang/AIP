package graph

import (
	"strings"
	"testing"
)

func TestTaskCapabilityLeaseIsBoundedToTaskAndRevision(t *testing.T) {
	candidate := CapabilityCandidate{
		ID: "read-only-inspector", Source: SourceSkill, Repository: "https://github.com/example/inspector",
		Commit: "abc123", SHA256: strings.Repeat("a", 64), License: "MIT", Policy: AutoReadOnly,
	}
	lease, err := NewTaskCapabilityLease("task-a", "revision-a", candidate, "D:/AIP/.toolchains/task-a/inspector", []string{"src"}, "deliver")
	if err != nil {
		t.Fatal(err)
	}
	if lease.Status != CapabilityLeasePreflight || lease.Receipt == nil || lease.Receipt.Enabled {
		t.Fatalf("new task lease was not a non-mutating preflight: %#v", lease)
	}
	if lease.CanUse("task-a", "revision-a") {
		t.Fatal("preflight lease unexpectedly became usable")
	}

	lease.Status = CapabilityLeaseActive
	lease.Receipt.Enabled = true
	lease.Receipt.Version = candidate.Commit
	lease.Receipt.ArtifactSHA256 = candidate.SHA256
	lease.Receipt.ContentSHA256 = strings.Repeat("e", 64)
	lease.Receipt.Files = []string{"SKILL.md"}
	if !lease.CanUse("task-a", "revision-a") {
		t.Fatalf("active matching lease was rejected: %#v", lease)
	}
	if lease.CanUse("task-b", "revision-a") || lease.CanUse("task-a", "revision-b") {
		t.Fatal("capability lease leaked across a task or revision")
	}

	dormant, err := lease.Expire(CapabilityLeaseDormant)
	if err != nil {
		t.Fatal(err)
	}
	if dormant.CanUse("task-a", "revision-a") || dormant.Receipt.Enabled {
		t.Fatalf("expired lease remained active: %#v", dormant)
	}
}

func TestCapabilityLeaseRejectsGlobalOrMismatchedReceipt(t *testing.T) {
	candidate := CapabilityCandidate{
		ID: "tool", Source: SourceSkill, Repository: "https://github.com/example/tool",
		Commit: "abc123", SHA256: strings.Repeat("b", 64), License: "MIT", Policy: AutoReadOnly,
	}
	lease, err := NewTaskCapabilityLease("task", "revision", candidate, "D:/AIP/.toolchains/task/tool", nil, "deliver")
	if err != nil {
		t.Fatal(err)
	}
	lease.ToolchainPath = "global"
	if err := lease.Validate(); err == nil {
		t.Fatal("global capability location was accepted")
	}
	lease.ToolchainPath = "D:/AIP/.toolchains/task/tool"
	lease.Receipt.CandidateID = "other"
	if err := lease.Validate(); err == nil {
		t.Fatal("mismatched capability receipt was accepted")
	}
}

func TestCapabilityLeaseRejectsMismatchedReadOnlyActivation(t *testing.T) {
	candidate := CapabilityCandidate{
		ID: "tool", Source: SourceSkill, Repository: "https://github.com/example/tool",
		Commit: "abc123", SHA256: strings.Repeat("c", 64), License: "MIT", Policy: AutoReadOnly,
	}
	lease, err := NewTaskCapabilityLease("task", "revision", candidate, "D:/AIP/.toolchains/task/tool", nil, "deliver")
	if err != nil {
		t.Fatal(err)
	}
	_, err = lease.ActivateReadOnly(CapabilityReceipt{
		CandidateID: candidate.ID, Version: candidate.Commit, ToolchainPath: lease.ToolchainPath,
		ArtifactSHA256: strings.Repeat("d", 64), ContentSHA256: strings.Repeat("e", 64), Files: []string{"SKILL.md"}, Enabled: true,
	})
	if err == nil || !strings.Contains(err.Error(), "artifact hash") {
		t.Fatalf("mismatched artifact hash activated a read-only lease: %v", err)
	}
	_, err = lease.ActivateReadOnly(CapabilityReceipt{
		CandidateID: candidate.ID, Version: candidate.Commit, ToolchainPath: lease.ToolchainPath,
		ArtifactSHA256: candidate.SHA256, ContentSHA256: strings.Repeat("e", 64), Files: nil, Enabled: true,
	})
	if err == nil || !strings.Contains(err.Error(), "file manifest") {
		t.Fatalf("missing manifest activated a read-only lease: %v", err)
	}
}
