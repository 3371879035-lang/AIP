// Package authority owns AIP product-level execution authority. It issues one
// immutable Grant per Run and compiles that decision for execution consumers;
// it is not a sandbox and does not execute tools.
package authority

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/recordauth"
	"reasonix/internal/aip/work"
)

type Capability string

const (
	ReadLocal             Capability = "READ_LOCAL"
	DiscloseToModel       Capability = "DISCLOSE_TO_MODEL"
	SendToNetwork         Capability = "SEND_TO_NETWORK"
	WriteOrDelete         Capability = "WRITE_OR_DELETE"
	UseCredential         Capability = "USE_CREDENTIAL"
	ExternalEffect        Capability = "EXTERNAL_EFFECT"
	ExecuteLocalProcess   Capability = "EXECUTE_LOCAL_PROCESS"
	UnconfinedHostProcess Capability = "UNCONFINED_HOST_PROCESS"
)

// Governor is the sole issuer and restorer of Authority Grants. Execution
// runtimes receive Grants, never the Governor.
type Governor struct {
	identity *recordauth.Owner
}

func NewGovernor() *Governor {
	return &Governor{identity: recordauth.NewOwner()}
}

func NewGovernorWithOwner(owner *recordauth.Owner) (*Governor, error) {
	if owner == nil || owner.ID() == "" {
		return nil, fmt.Errorf("persisted Authority owner is required")
	}
	return &Governor{identity: owner}, nil
}

type GrantSpec struct {
	ID              string
	RunID           string
	RunLineageID    string
	ConversationID  string
	TurnID          string
	Capabilities    []Capability
	ReadRoots       []string
	ReadFiles       []string
	DisclosureRoots []string
	DisclosureFiles []string
	WriteRoots      []string
}

// Scope is the product entry's explicit Authority decision. It carries no
// subject identity; the Governor narrows and binds it to exactly one persistent
// Run or one ephemeral Interaction Turn.
type Scope struct {
	Capabilities    []Capability
	ReadRoots       []string
	ReadFiles       []string
	DisclosureRoots []string
	DisclosureFiles []string
	WriteRoots      []string
}

// Grant is immutable after construction. Collections are private and
// accessors return copies, so a Worker request cannot enlarge Authority.
type Grant struct {
	owner           *recordauth.Owner
	id              string
	runID           string
	runLineageID    string
	conversationID  string
	turnID          string
	capabilities    map[Capability]struct{}
	readRoots       []string
	readFiles       []string
	disclosureRoots []string
	disclosureFiles []string
	writeRoots      []string
}

func (g *Governor) NewGrant(spec GrantSpec) (Grant, error) {
	if g == nil || g.identity == nil {
		return Grant{}, fmt.Errorf("Authority Governor is required")
	}
	if !safeID(spec.ID) || !validSubject(spec) {
		return Grant{}, fmt.Errorf("valid authority and exactly one Run or Interaction subject are required")
	}
	capabilities := make(map[Capability]struct{}, len(spec.Capabilities))
	for _, capability := range spec.Capabilities {
		if !validCapability(capability) {
			return Grant{}, fmt.Errorf("unknown capability %q", capability)
		}
		capabilities[capability] = struct{}{}
	}
	readRoots, err := canonicalRoots(spec.ReadRoots)
	if err != nil {
		return Grant{}, fmt.Errorf("read roots: %w", err)
	}
	disclosureRoots, err := canonicalRoots(spec.DisclosureRoots)
	if err != nil {
		return Grant{}, fmt.Errorf("disclosure roots: %w", err)
	}
	writeRoots, err := canonicalRoots(spec.WriteRoots)
	if err != nil {
		return Grant{}, fmt.Errorf("write roots: %w", err)
	}
	readFiles, err := canonicalFiles(spec.ReadFiles)
	if err != nil {
		return Grant{}, fmt.Errorf("read files: %w", err)
	}
	disclosureFiles, err := canonicalFiles(spec.DisclosureFiles)
	if err != nil {
		return Grant{}, fmt.Errorf("disclosure files: %w", err)
	}
	if err := requirePathCapability(capabilities, ReadLocal, readRoots, readFiles); err != nil {
		return Grant{}, err
	}
	if err := requirePathCapability(capabilities, DiscloseToModel, disclosureRoots, disclosureFiles); err != nil {
		return Grant{}, err
	}
	if err := requireRootCapability(capabilities, WriteOrDelete, writeRoots); err != nil {
		return Grant{}, err
	}
	if spec.TurnID != "" && (len(writeRoots) != 0 || containsCapability(spec.Capabilities, WriteOrDelete)) {
		return Grant{}, fmt.Errorf("Interaction Authority cannot grant writes")
	}
	if err := requireCapabilityDependency(capabilities, UnconfinedHostProcess, ExecuteLocalProcess); err != nil {
		return Grant{}, err
	}
	return Grant{
		owner: g.identity, id: spec.ID, runID: spec.RunID, runLineageID: spec.RunLineageID,
		conversationID: spec.ConversationID, turnID: spec.TurnID,
		capabilities: capabilities, readRoots: readRoots, readFiles: readFiles,
		disclosureRoots: disclosureRoots, disclosureFiles: disclosureFiles, writeRoots: writeRoots,
	}, nil
}

// NewInteractionGrant narrows a product Scope to the local read and model
// disclosure capabilities required by one non-persistent Interaction Turn. It
// uses the same Governor and path semantics as Run Authority and cannot grant
// writes, processes, networking, credentials, or external effects.
func (g *Governor) NewInteractionGrant(id, conversationID, turnID string, scope Scope) (Grant, error) {
	capabilities := make([]Capability, 0, 2)
	if containsCapability(scope.Capabilities, ReadLocal) {
		capabilities = append(capabilities, ReadLocal)
	}
	if containsCapability(scope.Capabilities, DiscloseToModel) {
		capabilities = append(capabilities, DiscloseToModel)
	}
	return g.NewGrant(GrantSpec{
		ID: id, ConversationID: conversationID, TurnID: turnID,
		Capabilities: capabilities,
		ReadRoots:    scope.ReadRoots, ReadFiles: scope.ReadFiles,
		DisclosureRoots: scope.DisclosureRoots, DisclosureFiles: scope.DisclosureFiles,
	})
}

func (g *Governor) NewRunGrant(id string, run work.RunRecord, scope Scope) (Grant, error) {
	if _, err := validateScope(scope); err != nil {
		return Grant{}, err
	}
	candidateRoot := run.CandidateWorkspaceRoot()
	readRoots := append([]string(nil), scope.ReadRoots...)
	readFiles := append([]string(nil), scope.ReadFiles...)
	disclosureRoots := append([]string(nil), scope.DisclosureRoots...)
	disclosureFiles := append([]string(nil), scope.DisclosureFiles...)
	writeRoots := append([]string(nil), scope.WriteRoots...)
	if containsCapability(scope.Capabilities, ReadLocal) {
		readRoots = append(readRoots, candidateRoot)
	}
	if containsCapability(scope.Capabilities, DiscloseToModel) {
		disclosureRoots = append(disclosureRoots, candidateRoot)
	}
	if containsCapability(scope.Capabilities, WriteOrDelete) {
		writeRoots = append(writeRoots, candidateRoot)
	}
	return g.NewGrant(GrantSpec{
		ID: id, RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: scope.Capabilities, ReadRoots: readRoots, ReadFiles: readFiles,
		DisclosureRoots: disclosureRoots, DisclosureFiles: disclosureFiles, WriteRoots: writeRoots,
	})
}

// ValidateScopeForWorkspace checks the authority needed by the current
// model-driven Engine before Host publishes any Run or Candidate state. It
// never adds a root or capability to the supplied Scope.
func ValidateScopeForWorkspace(scope Scope, workspace string) error {
	validated, err := validateScope(scope)
	if err != nil {
		return err
	}
	if _, ok := validated.capabilities[ReadLocal]; !ok || !pathWithinRoots(workspace, validated.readRoots) {
		return fmt.Errorf("workspace is not covered by explicit READ_LOCAL Authority")
	}
	if _, ok := validated.capabilities[DiscloseToModel]; !ok || !pathWithinRoots(workspace, validated.disclosureRoots) {
		return fmt.Errorf("workspace is not covered by explicit DISCLOSE_TO_MODEL Authority")
	}
	return nil
}

// ValidateScopeForInputSpecs authorizes input paths before RegisterInputs opens
// and hashes their contents. Local identification is independent from model
// disclosure, which is checked when a model-facing capability is constructed.
func ValidateScopeForInputSpecs(scope Scope, specs []work.InputSpec) error {
	validated, err := validateScope(scope)
	if err != nil {
		return err
	}
	for index, spec := range specs {
		path := strings.TrimSpace(spec.Path)
		if path == "" {
			return fmt.Errorf("task input %d path is required", index+1)
		}
		resolved, err := resolvePathWithExistingParent(path)
		if err != nil {
			return fmt.Errorf("resolve task input %d: %w", index+1, err)
		}
		if _, ok := validated.capabilities[ReadLocal]; !ok ||
			(!pathWithinRoots(resolved, validated.readRoots) && !pathMatchesFiles(resolved, validated.readFiles)) {
			return fmt.Errorf("task input %d is not covered by explicit READ_LOCAL Authority", index+1)
		}
	}
	return nil
}

func ValidateScopeForInputs(scope Scope, inputs []work.InputArtifact) error {
	validated, err := validateScope(scope)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if _, ok := validated.capabilities[ReadLocal]; !ok ||
			(!pathWithinRoots(input.Path, validated.readRoots) && !pathMatchesFiles(input.Path, validated.readFiles)) {
			return fmt.Errorf("task input %s is not covered by explicit READ_LOCAL Authority", input.ID)
		}
	}
	return nil
}

func ValidateScopeForDisclosureInputs(scope Scope, inputs []work.InputArtifact) error {
	validated, err := validateScope(scope)
	if err != nil {
		return err
	}
	for _, input := range inputs {
		if _, ok := validated.capabilities[DiscloseToModel]; !ok ||
			(!pathWithinRoots(input.Path, validated.disclosureRoots) && !pathMatchesFiles(input.Path, validated.disclosureFiles)) {
			return fmt.Errorf("task input %s is not covered by explicit DISCLOSE_TO_MODEL Authority", input.ID)
		}
	}
	return nil
}

type validatedScope struct {
	capabilities    map[Capability]struct{}
	readRoots       []string
	readFiles       []string
	disclosureRoots []string
	disclosureFiles []string
	writeRoots      []string
}

func validateScope(scope Scope) (validatedScope, error) {
	capabilities := make(map[Capability]struct{}, len(scope.Capabilities))
	for _, capability := range scope.Capabilities {
		if !validCapability(capability) {
			return validatedScope{}, fmt.Errorf("unknown capability %q", capability)
		}
		capabilities[capability] = struct{}{}
	}
	readRoots, err := canonicalRoots(scope.ReadRoots)
	if err != nil {
		return validatedScope{}, fmt.Errorf("read roots: %w", err)
	}
	disclosureRoots, err := canonicalRoots(scope.DisclosureRoots)
	if err != nil {
		return validatedScope{}, fmt.Errorf("disclosure roots: %w", err)
	}
	readFiles, err := canonicalFiles(scope.ReadFiles)
	if err != nil {
		return validatedScope{}, fmt.Errorf("read files: %w", err)
	}
	disclosureFiles, err := canonicalFiles(scope.DisclosureFiles)
	if err != nil {
		return validatedScope{}, fmt.Errorf("disclosure files: %w", err)
	}
	writeRoots, err := canonicalRoots(scope.WriteRoots)
	if err != nil {
		return validatedScope{}, fmt.Errorf("write roots: %w", err)
	}
	// An empty write scope binds only to the Run's isolated candidate later.
	if len(writeRoots) != 0 && !containsCapability(scope.Capabilities, WriteOrDelete) {
		return validatedScope{}, fmt.Errorf("write roots supplied without WRITE_OR_DELETE")
	}
	if err := requirePathCapability(capabilities, ReadLocal, readRoots, readFiles); err != nil {
		return validatedScope{}, err
	}
	if err := requirePathCapability(capabilities, DiscloseToModel, disclosureRoots, disclosureFiles); err != nil {
		return validatedScope{}, err
	}
	if err := requireCapabilityDependency(capabilities, UnconfinedHostProcess, ExecuteLocalProcess); err != nil {
		return validatedScope{}, err
	}
	return validatedScope{
		capabilities: capabilities, readRoots: readRoots, readFiles: readFiles,
		disclosureRoots: disclosureRoots, disclosureFiles: disclosureFiles, writeRoots: writeRoots,
	}, nil
}

func containsCapability(capabilities []Capability, expected Capability) bool {
	for _, capability := range capabilities {
		if capability == expected {
			return true
		}
	}
	return false
}

func (g Grant) ID() string             { return g.id }
func (g Grant) RunID() string          { return g.runID }
func (g Grant) RunLineageID() string   { return g.runLineageID }
func (g Grant) ConversationID() string { return g.conversationID }
func (g Grant) TurnID() string         { return g.turnID }

func (g Grant) Capabilities() []Capability {
	result := make([]Capability, 0, len(g.capabilities))
	for _, capability := range allCapabilities {
		if g.Allows(capability) {
			result = append(result, capability)
		}
	}
	return result
}

func (g Grant) ReadRoots() []string       { return append([]string(nil), g.readRoots...) }
func (g Grant) ReadFiles() []string       { return append([]string(nil), g.readFiles...) }
func (g Grant) DisclosureRoots() []string { return append([]string(nil), g.disclosureRoots...) }
func (g Grant) DisclosureFiles() []string { return append([]string(nil), g.disclosureFiles...) }
func (g Grant) WriteRoots() []string      { return append([]string(nil), g.writeRoots...) }

func (g Grant) Allows(capability Capability) bool {
	_, ok := g.capabilities[capability]
	return ok
}

func (g Grant) AllowsReadPath(path string) bool {
	return g.Allows(ReadLocal) && (pathWithinRoots(path, g.readRoots) || pathMatchesFiles(path, g.readFiles))
}

func (g Grant) AllowsDisclosurePath(path string) bool {
	return g.Allows(DiscloseToModel) && (pathWithinRoots(path, g.disclosureRoots) || pathMatchesFiles(path, g.disclosureFiles))
}

func (g Grant) AllowsWritePath(path string) bool {
	return g.Allows(WriteOrDelete) && pathWithinRoots(path, g.writeRoots)
}

// ValidateForRun ensures that the persisted Grant is the one selected by this
// exact Run lineage and, when writes are granted, covers its candidate.
func ValidateForRun(grant Grant, run work.RunRecord) error {
	if err := validateGrant(grant); err != nil {
		return err
	}
	if grant.ID() != run.AuthorityGrantID() || grant.RunID() != run.ID() ||
		grant.RunLineageID() != run.LineageID() {
		return fmt.Errorf("Authority Grant does not belong to this Run lineage")
	}
	if grant.Allows(WriteOrDelete) && !grant.AllowsWritePath(run.CandidateWorkspaceRoot()) {
		return fmt.Errorf("Authority Grant does not permit the Run candidate workspace")
	}
	return nil
}

func ValidateForTurn(grant Grant, conversationID, turnID string) error {
	if err := validateGrant(grant); err != nil {
		return err
	}
	if !safeID(conversationID) || !safeID(turnID) || grant.ConversationID() != conversationID ||
		grant.TurnID() != turnID || grant.RunID() != "" || grant.RunLineageID() != "" {
		return fmt.Errorf("Authority Grant does not belong to this Interaction Turn")
	}
	return nil
}

type grantWire struct {
	GovernorID      string       `json:"governor_id"`
	ID              string       `json:"id"`
	RunID           string       `json:"run_id"`
	RunLineageID    string       `json:"run_lineage_id"`
	Capabilities    []Capability `json:"capabilities"`
	ReadRoots       []string     `json:"read_roots,omitempty"`
	ReadFiles       []string     `json:"read_files,omitempty"`
	DisclosureRoots []string     `json:"disclosure_roots,omitempty"`
	DisclosureFiles []string     `json:"disclosure_files,omitempty"`
	WriteRoots      []string     `json:"write_roots,omitempty"`
	AuthTag         string       `json:"auth_tag"`
}

func (g Grant) MarshalJSON() ([]byte, error) {
	if err := validateGrant(g); err != nil {
		return nil, err
	}
	if g.TurnID() != "" {
		return nil, fmt.Errorf("Interaction Authority is ephemeral and cannot be persisted")
	}
	wire := grantWire{
		GovernorID: g.owner.ID(), ID: g.id, RunID: g.runID, RunLineageID: g.runLineageID,
		Capabilities: g.Capabilities(), ReadRoots: g.ReadRoots(), ReadFiles: g.ReadFiles(),
		DisclosureRoots: g.DisclosureRoots(), DisclosureFiles: g.DisclosureFiles(), WriteRoots: g.WriteRoots(),
	}
	wire.AuthTag = signWire(g.owner, wire)
	return json.Marshal(wire)
}

func (*Grant) UnmarshalJSON([]byte) error {
	return fmt.Errorf("Authority Grants must be restored by their Governor")
}

func (g *Governor) RestoreGrant(data []byte) (Grant, error) {
	if g == nil || g.identity == nil {
		return Grant{}, fmt.Errorf("Authority Governor is required")
	}
	var wire grantWire
	if err := recordauth.DecodeStrict(data, &wire); err != nil {
		return Grant{}, err
	}
	if wire.GovernorID != g.identity.ID() {
		return Grant{}, fmt.Errorf("Authority Grant belongs to another Governor")
	}
	if !verifyWire(g.identity, wire.AuthTag, wire) {
		return Grant{}, fmt.Errorf("Authority Grant authentication failed")
	}
	return g.NewGrant(GrantSpec{
		ID: wire.ID, RunID: wire.RunID, RunLineageID: wire.RunLineageID,
		Capabilities: wire.Capabilities, ReadRoots: wire.ReadRoots, ReadFiles: wire.ReadFiles,
		DisclosureRoots: wire.DisclosureRoots, DisclosureFiles: wire.DisclosureFiles, WriteRoots: wire.WriteRoots,
	})
}

// Request describes an action denied by the current Grant. It is data for an
// execution Fact; recording it cannot mutate or replace the Grant.
type Request struct {
	GrantID              string       `json:"grant_id"`
	RunID                string       `json:"run_id"`
	RunLineageID         string       `json:"run_lineage_id"`
	ConversationID       string       `json:"conversation_id,omitempty"`
	TurnID               string       `json:"turn_id,omitempty"`
	ToolName             string       `json:"tool_name"`
	Path                 string       `json:"path,omitempty"`
	RequiredCapabilities []Capability `json:"required_capabilities,omitempty"`
	Reason               string       `json:"reason"`
}

var allCapabilities = []Capability{
	ReadLocal, DiscloseToModel, SendToNetwork, WriteOrDelete, UseCredential, ExternalEffect,
	ExecuteLocalProcess, UnconfinedHostProcess,
}

func validCapability(capability Capability) bool {
	for _, candidate := range allCapabilities {
		if capability == candidate {
			return true
		}
	}
	return false
}

func validateGrant(grant Grant) error {
	if grant.owner == nil || !safeID(grant.owner.ID()) || !safeID(grant.id) ||
		!validGrantSubject(grant) {
		return fmt.Errorf("invalid Authority Grant identity")
	}
	for capability := range grant.capabilities {
		if !validCapability(capability) {
			return fmt.Errorf("invalid Authority Grant capability %q", capability)
		}
	}
	if err := requirePathCapability(grant.capabilities, ReadLocal, grant.readRoots, grant.readFiles); err != nil {
		return err
	}
	if err := requirePathCapability(grant.capabilities, DiscloseToModel, grant.disclosureRoots, grant.disclosureFiles); err != nil {
		return err
	}
	if err := requireCapabilityDependency(grant.capabilities, UnconfinedHostProcess, ExecuteLocalProcess); err != nil {
		return err
	}
	return requireRootCapability(grant.capabilities, WriteOrDelete, grant.writeRoots)
}

func validSubject(spec GrantSpec) bool {
	run := safeID(spec.RunID) && safeID(spec.RunLineageID) && spec.ConversationID == "" && spec.TurnID == ""
	turn := safeID(spec.ConversationID) && safeID(spec.TurnID) && spec.RunID == "" && spec.RunLineageID == ""
	return run != turn
}

func validGrantSubject(grant Grant) bool {
	run := safeID(grant.runID) && safeID(grant.runLineageID) && grant.conversationID == "" && grant.turnID == ""
	turn := safeID(grant.conversationID) && safeID(grant.turnID) && grant.runID == "" && grant.runLineageID == ""
	return run != turn
}

func canonicalRoots(roots []string) ([]string, error) {
	seen := make(map[string]struct{}, len(roots))
	result := make([]string, 0, len(roots))
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			return nil, fmt.Errorf("authority root must not be blank")
		}
		abs, err := filepath.Abs(strings.TrimSpace(root))
		if err != nil {
			return nil, err
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", resolved)
		}
		key := filepath.Clean(resolved)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	return result, nil
}

func canonicalFiles(files []string) ([]string, error) {
	seen := make(map[string]struct{}, len(files))
	result := make([]string, 0, len(files))
	for _, path := range files {
		abs, err := filepath.Abs(strings.TrimSpace(path))
		if err != nil {
			return nil, err
		}
		leaf, err := os.Lstat(abs)
		if err != nil {
			return nil, err
		}
		if leaf.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s is a leaf symlink", abs)
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", resolved)
		}
		key := filepath.Clean(resolved)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, key)
	}
	return result, nil
}

func requirePathCapability(capabilities map[Capability]struct{}, capability Capability, roots, files []string) error {
	_, allowed := capabilities[capability]
	if allowed && len(roots) == 0 && len(files) == 0 {
		return fmt.Errorf("%s requires at least one root or file", capability)
	}
	if !allowed && (len(roots) != 0 || len(files) != 0) {
		return fmt.Errorf("paths supplied without %s", capability)
	}
	return nil
}

func requireRootCapability(capabilities map[Capability]struct{}, capability Capability, roots []string) error {
	_, allowed := capabilities[capability]
	if allowed && len(roots) == 0 {
		return fmt.Errorf("%s requires at least one root", capability)
	}
	if !allowed && len(roots) != 0 {
		return fmt.Errorf("roots supplied without %s", capability)
	}
	return nil
}

func requireCapabilityDependency(capabilities map[Capability]struct{}, capability, required Capability) error {
	if _, allowed := capabilities[capability]; !allowed {
		return nil
	}
	if _, allowed := capabilities[required]; !allowed {
		return fmt.Errorf("%s requires %s", capability, required)
	}
	return nil
}

func pathWithinRoots(path string, roots []string) bool {
	resolved, err := resolvePathWithExistingParent(path)
	if err != nil {
		return false
	}
	for _, root := range roots {
		if within(resolved, root) {
			return true
		}
	}
	return false
}

func pathMatchesFiles(path string, files []string) bool {
	resolved, err := resolvePathWithExistingParent(path)
	if err != nil {
		return false
	}
	for _, file := range files {
		if rel, relErr := filepath.Rel(file, resolved); relErr == nil && rel == "." {
			return true
		}
	}
	return false
}

func resolvePathWithExistingParent(path string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	current := filepath.Clean(abs)
	var suffix []string
	for {
		_, err := os.Lstat(current)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
	resolved, err := filepath.EvalSymlinks(current)
	if err != nil {
		return "", err
	}
	for index := len(suffix) - 1; index >= 0; index-- {
		resolved = filepath.Join(resolved, suffix[index])
	}
	return filepath.Clean(resolved), nil
}

func within(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !filepath.IsAbs(rel) &&
		!strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func signWire(identity *recordauth.Owner, wire grantWire) string {
	wire.AuthTag = ""
	data, err := json.Marshal(wire)
	if err != nil {
		panic(fmt.Sprintf("marshal Authority Grant for authentication: %v", err))
	}
	return identity.Sign(data)
}

func verifyWire(identity *recordauth.Owner, tag string, wire grantWire) bool {
	wire.AuthTag = ""
	data, err := json.Marshal(wire)
	if err != nil {
		return false
	}
	return identity.Verify(tag, data)
}

func safeID(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || value == "." || value == ".." {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.' {
			continue
		}
		return false
	}
	return true
}
