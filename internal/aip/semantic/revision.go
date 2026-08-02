package semantic

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

type SpecChangeKind string

const (
	SpecAdded    SpecChangeKind = "added"
	SpecModified SpecChangeKind = "modified"
	SpecRemoved  SpecChangeKind = "removed"
)

type SpecChange struct {
	Kind          SpecChangeKind `json:"kind"`
	RequirementID string         `json:"requirement_id"`
	Before        string         `json:"before,omitempty"`
	After         string         `json:"after,omitempty"`
}

type SpecDelta struct {
	FromRevisionSHA256       string       `json:"from_revision_sha256"`
	ToRevisionSHA256         string       `json:"to_revision_sha256"`
	Reason                   string       `json:"reason"`
	Source                   string       `json:"source"`
	Changes                  []SpecChange `json:"changes"`
	AcceptanceChanged        bool         `json:"acceptance_changed"`
	RequiresUserConfirmation bool         `json:"requires_user_confirmation"`
	InvalidatesExecution     bool         `json:"invalidates_execution"`
	SemanticChanged          bool         `json:"semantic_changed,omitempty"`
	AuditChanged             bool         `json:"audit_changed,omitempty"`
	GraphChanged             bool         `json:"graph_changed,omitempty"`
}

type FrozenProgramRevision struct {
	Program             Program `json:"program"`
	SemanticHashVersion string  `json:"semantic_hash_version"`
	SemanticSHA256      string  `json:"semantic_sha256"`
	AuditSHA256         string  `json:"audit_sha256"`
	GraphSHA256         string  `json:"graph_sha256"`
}

type FrozenRevision struct {
	Requirement RequirementRevision `json:"requirement_revision"`
	Acceptance  AcceptanceRevision  `json:"acceptance_revision"`
	SHA256      string              `json:"sha256"`
}

func Freeze(requirement RequirementRevision, acceptance AcceptanceRevision) (FrozenRevision, error) {
	var err error
	requirement, acceptance, err = cloneRevisionValues(requirement, acceptance)
	if err != nil {
		return FrozenRevision{}, err
	}
	requirement.Status = Frozen
	acceptance.Status = Frozen
	if requirement.ID == "" || acceptance.ID == "" || acceptance.RequirementRevisionID != requirement.ID {
		return FrozenRevision{}, fmt.Errorf("revision ids are missing or do not match")
	}
	program := Program{Version: Version, Requirement: requirement, Acceptance: acceptance, Implementation: Implementation{Kind: "repository_change"}}
	if err := Validate(program); err != nil {
		return FrozenRevision{}, err
	}
	requirement = Normalize(program).Requirement
	acceptance = Normalize(program).Acceptance
	hash, err := contract.SHA256(struct {
		Requirement RequirementRevision `json:"requirement_revision"`
		Acceptance  AcceptanceRevision  `json:"acceptance_revision"`
	}{requirement, acceptance})
	if err != nil {
		return FrozenRevision{}, err
	}
	return FrozenRevision{Requirement: requirement, Acceptance: acceptance, SHA256: hash}, nil
}

func cloneRevisionValues(requirement RequirementRevision, acceptance AcceptanceRevision) (RequirementRevision, AcceptanceRevision, error) {
	data, err := json.Marshal(struct {
		Requirement RequirementRevision `json:"requirement"`
		Acceptance  AcceptanceRevision  `json:"acceptance"`
	}{requirement, acceptance})
	if err != nil {
		return RequirementRevision{}, AcceptanceRevision{}, err
	}
	var cloned struct {
		Requirement RequirementRevision `json:"requirement"`
		Acceptance  AcceptanceRevision  `json:"acceptance"`
	}
	if err := json.Unmarshal(data, &cloned); err != nil {
		return RequirementRevision{}, AcceptanceRevision{}, err
	}
	return cloned.Requirement, cloned.Acceptance, nil
}

func Revise(previous FrozenRevision, requirement RequirementRevision, acceptance AcceptanceRevision, note string) (FrozenRevision, FrozenRevision, error) {
	previous.Requirement.Status = Revised
	previous.Acceptance.Status = Revised
	if requirement.ID == previous.Requirement.ID || acceptance.ID == previous.Acceptance.ID {
		return FrozenRevision{}, FrozenRevision{}, fmt.Errorf("revision must use new ids")
	}
	requirement.ParentID = previous.Requirement.ID
	acceptance.ParentID = previous.Acceptance.ID
	requirement.Version = previous.Requirement.Version + 1
	acceptance.RequirementRevisionID = requirement.ID
	requirement.RevisionNote = note
	acceptance.RevisionNote = note
	next, err := Freeze(requirement, acceptance)
	if err != nil {
		return FrozenRevision{}, FrozenRevision{}, err
	}
	return previous, next, nil
}

func BuildSpecDelta(previous, next FrozenRevision, reason, source string) (SpecDelta, error) {
	reason = strings.TrimSpace(reason)
	source = strings.TrimSpace(source)
	if previous.SHA256 == "" || next.SHA256 == "" || reason == "" || source == "" {
		return SpecDelta{}, fmt.Errorf("spec delta requires frozen revisions, reason, and source")
	}
	before := map[string]Requirement{}
	after := map[string]Requirement{}
	for _, item := range previous.Requirement.Requirements {
		before[item.ID] = item
	}
	for _, item := range next.Requirement.Requirements {
		after[item.ID] = item
	}
	changes := []SpecChange{}
	for id, item := range before {
		nextItem, ok := after[id]
		if !ok {
			changes = append(changes, SpecChange{Kind: SpecRemoved, RequirementID: id, Before: item.Description})
			continue
		}
		if !reflect.DeepEqual(item, nextItem) {
			changes = append(changes, SpecChange{Kind: SpecModified, RequirementID: id, Before: item.Description, After: nextItem.Description})
		}
	}
	for id, item := range after {
		if _, ok := before[id]; !ok {
			changes = append(changes, SpecChange{Kind: SpecAdded, RequirementID: id, After: item.Description})
		}
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].RequirementID != changes[j].RequirementID {
			return changes[i].RequirementID < changes[j].RequirementID
		}
		return changes[i].Kind < changes[j].Kind
	})
	acceptanceChanged := !reflect.DeepEqual(acceptanceMeaningForDelta(previous.Acceptance), acceptanceMeaningForDelta(next.Acceptance))
	if len(changes) == 0 && !acceptanceChanged {
		return SpecDelta{}, fmt.Errorf("spec delta has no semantic change")
	}
	return SpecDelta{
		FromRevisionSHA256: previous.SHA256, ToRevisionSHA256: next.SHA256,
		Reason: reason, Source: source, Changes: changes, AcceptanceChanged: acceptanceChanged,
		RequiresUserConfirmation: len(changes) > 0,
		InvalidatesExecution:     previous.SHA256 != next.SHA256,
	}, nil
}

func FreezeCompiled(compiled CompileResult) (FrozenProgramRevision, error) {
	recompiled, err := Compile(compiled.Program.Requirement, compiled.Program.Acceptance, compiled.Program.Implementation)
	if err != nil {
		return FrozenProgramRevision{}, err
	}
	auditHash, err := contract.SHA256(compiled.Program)
	if err != nil {
		return FrozenProgramRevision{}, err
	}
	if recompiled.SemanticSHA256 != compiled.SemanticSHA256 || auditHash != compiled.AuditSHA256 || recompiled.GraphSHA256 != compiled.GraphSHA256 {
		return FrozenProgramRevision{}, fmt.Errorf("compiled program evidence does not match its frozen revisions")
	}
	return FrozenProgramRevision{
		Program: recompiled.Program, SemanticHashVersion: recompiled.SemanticHashVersion,
		SemanticSHA256: recompiled.SemanticSHA256, AuditSHA256: recompiled.AuditSHA256,
		GraphSHA256: recompiled.GraphSHA256,
	}, nil
}

func BuildCompiledSpecDelta(previous, next FrozenProgramRevision, reason, source string) (SpecDelta, error) {
	reason = strings.TrimSpace(reason)
	source = strings.TrimSpace(source)
	if previous.SemanticSHA256 == "" || next.SemanticSHA256 == "" || reason == "" || source == "" {
		return SpecDelta{}, fmt.Errorf("compiled spec delta requires frozen programs, reason, and source")
	}
	semanticChanged := previous.SemanticSHA256 != next.SemanticSHA256
	auditChanged := previous.AuditSHA256 != next.AuditSHA256
	graphChanged := previous.GraphSHA256 != next.GraphSHA256
	if !semanticChanged && !auditChanged && !graphChanged {
		return SpecDelta{}, fmt.Errorf("compiled spec delta has no change")
	}
	return SpecDelta{
		FromRevisionSHA256: previous.AuditSHA256, ToRevisionSHA256: next.AuditSHA256,
		Reason: reason, Source: source, RequiresUserConfirmation: semanticChanged,
		InvalidatesExecution: semanticChanged || graphChanged,
		SemanticChanged:      semanticChanged, AuditChanged: auditChanged, GraphChanged: graphChanged,
	}, nil
}

func acceptanceMeaningForDelta(value AcceptanceRevision) any {
	value = Normalize(Program{Acceptance: value}).Acceptance
	return struct {
		Cases               []BehaviorCase `json:"cases"`
		Assertions          []Acceptance   `json:"assertions"`
		PublicTestSHA256    string         `json:"public_test_sha256,omitempty"`
		HiddenOverlaySHA256 string         `json:"hidden_overlay_sha256,omitempty"`
	}{value.Cases, value.Assertions, value.PublicTestSHA256, value.HiddenOverlaySHA256}
}
