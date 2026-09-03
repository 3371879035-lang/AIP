// Package authority owns AIP product-level execution authority. It issues one
// immutable Grant per Run and compiles that decision for execution consumers;
// it is not a sandbox and does not execute tools.
package authority

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/work"
)

type Capability string

const (
	ReadLocal       Capability = "READ_LOCAL"
	DiscloseToModel Capability = "DISCLOSE_TO_MODEL"
	SendToNetwork   Capability = "SEND_TO_NETWORK"
	WriteOrDelete   Capability = "WRITE_OR_DELETE"
	UseCredential   Capability = "USE_CREDENTIAL"
	ExternalEffect  Capability = "EXTERNAL_EFFECT"
)

// Governor is the sole issuer and restorer of Authority Grants. Execution
// runtimes receive Grants, never the Governor.
type Governor struct {
	identity *governorIdentity
}

type governorIdentity struct {
	id  string
	key [32]byte
}

func NewGovernor() *Governor {
	identity := &governorIdentity{}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(fmt.Sprintf("create Authority Governor identity: %v", err))
	}
	identity.id = hex.EncodeToString(id[:])
	if _, err := rand.Read(identity.key[:]); err != nil {
		panic(fmt.Sprintf("create Authority Governor authentication key: %v", err))
	}
	return &Governor{identity: identity}
}

type GrantSpec struct {
	ID              string
	RunID           string
	RunLineageID    string
	Capabilities    []Capability
	ReadRoots       []string
	DisclosureRoots []string
	WriteRoots      []string
}

// Grant is immutable after construction. Collections are private and
// accessors return copies, so a Worker request cannot enlarge Authority.
type Grant struct {
	owner           *governorIdentity
	id              string
	runID           string
	runLineageID    string
	capabilities    map[Capability]struct{}
	readRoots       []string
	disclosureRoots []string
	writeRoots      []string
}

func (g *Governor) NewGrant(spec GrantSpec) (Grant, error) {
	if g == nil || g.identity == nil {
		return Grant{}, fmt.Errorf("Authority Governor is required")
	}
	if !safeID(spec.ID) || !safeID(spec.RunID) || !safeID(spec.RunLineageID) {
		return Grant{}, fmt.Errorf("valid authority, Run, and Run lineage ids are required")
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
	if err := requireRootCapability(capabilities, ReadLocal, readRoots); err != nil {
		return Grant{}, err
	}
	if err := requireRootCapability(capabilities, DiscloseToModel, disclosureRoots); err != nil {
		return Grant{}, err
	}
	if err := requireRootCapability(capabilities, WriteOrDelete, writeRoots); err != nil {
		return Grant{}, err
	}
	return Grant{
		owner: g.identity, id: spec.ID, runID: spec.RunID, runLineageID: spec.RunLineageID,
		capabilities: capabilities, readRoots: readRoots,
		disclosureRoots: disclosureRoots, writeRoots: writeRoots,
	}, nil
}

func (g *Governor) NewFirstSliceGrant(id string, run work.RunRecord, readRoot string) (Grant, error) {
	return g.NewGrant(GrantSpec{
		ID: id, RunID: run.ID(), RunLineageID: run.LineageID(),
		Capabilities: []Capability{ReadLocal, DiscloseToModel, WriteOrDelete},
		ReadRoots:    []string{readRoot}, DisclosureRoots: []string{readRoot},
		WriteRoots: []string{run.CandidateWorkspaceRoot()},
	})
}

func (g Grant) ID() string           { return g.id }
func (g Grant) RunID() string        { return g.runID }
func (g Grant) RunLineageID() string { return g.runLineageID }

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
func (g Grant) DisclosureRoots() []string { return append([]string(nil), g.disclosureRoots...) }
func (g Grant) WriteRoots() []string      { return append([]string(nil), g.writeRoots...) }

func (g Grant) Allows(capability Capability) bool {
	_, ok := g.capabilities[capability]
	return ok
}

func (g Grant) AllowsReadPath(path string) bool {
	return g.Allows(ReadLocal) && pathWithinRoots(path, g.readRoots)
}

func (g Grant) AllowsDisclosurePath(path string) bool {
	return g.Allows(DiscloseToModel) && pathWithinRoots(path, g.disclosureRoots)
}

func (g Grant) AllowsWritePath(path string) bool {
	return g.Allows(WriteOrDelete) && pathWithinRoots(path, g.writeRoots)
}

// ValidateForRun ensures that the persisted Grant is the one selected by this
// exact Run lineage and authorizes only its isolated candidate for writes.
func ValidateForRun(grant Grant, run work.RunRecord) error {
	if err := validateGrant(grant); err != nil {
		return err
	}
	if grant.ID() != run.AuthorityGrantID() || grant.RunID() != run.ID() ||
		grant.RunLineageID() != run.LineageID() {
		return fmt.Errorf("Authority Grant does not belong to this Run lineage")
	}
	if !grant.AllowsWritePath(run.CandidateWorkspaceRoot()) {
		return fmt.Errorf("Authority Grant does not permit the Run candidate workspace")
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
	DisclosureRoots []string     `json:"disclosure_roots,omitempty"`
	WriteRoots      []string     `json:"write_roots,omitempty"`
	AuthTag         string       `json:"auth_tag"`
}

func (g Grant) MarshalJSON() ([]byte, error) {
	if err := validateGrant(g); err != nil {
		return nil, err
	}
	wire := grantWire{
		GovernorID: g.owner.id, ID: g.id, RunID: g.runID, RunLineageID: g.runLineageID,
		Capabilities: g.Capabilities(), ReadRoots: g.ReadRoots(),
		DisclosureRoots: g.DisclosureRoots(), WriteRoots: g.WriteRoots(),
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
	if err := decodeStrict(data, &wire); err != nil {
		return Grant{}, err
	}
	if wire.GovernorID != g.identity.id {
		return Grant{}, fmt.Errorf("Authority Grant belongs to another Governor")
	}
	if !verifyWire(g.identity, wire.AuthTag, wire) {
		return Grant{}, fmt.Errorf("Authority Grant authentication failed")
	}
	return g.NewGrant(GrantSpec{
		ID: wire.ID, RunID: wire.RunID, RunLineageID: wire.RunLineageID,
		Capabilities: wire.Capabilities, ReadRoots: wire.ReadRoots,
		DisclosureRoots: wire.DisclosureRoots, WriteRoots: wire.WriteRoots,
	})
}

// Request describes an action denied by the current Grant. It is data for an
// execution Fact; recording it cannot mutate or replace the Grant.
type Request struct {
	GrantID              string       `json:"grant_id"`
	RunID                string       `json:"run_id"`
	RunLineageID         string       `json:"run_lineage_id"`
	ToolName             string       `json:"tool_name"`
	Path                 string       `json:"path,omitempty"`
	RequiredCapabilities []Capability `json:"required_capabilities,omitempty"`
	Reason               string       `json:"reason"`
}

var allCapabilities = []Capability{
	ReadLocal, DiscloseToModel, SendToNetwork, WriteOrDelete, UseCredential, ExternalEffect,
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
	if grant.owner == nil || !safeID(grant.owner.id) || !safeID(grant.id) ||
		!safeID(grant.runID) || !safeID(grant.runLineageID) {
		return fmt.Errorf("invalid Authority Grant identity")
	}
	for capability := range grant.capabilities {
		if !validCapability(capability) {
			return fmt.Errorf("invalid Authority Grant capability %q", capability)
		}
	}
	if err := requireRootCapability(grant.capabilities, ReadLocal, grant.readRoots); err != nil {
		return err
	}
	if err := requireRootCapability(grant.capabilities, DiscloseToModel, grant.disclosureRoots); err != nil {
		return err
	}
	return requireRootCapability(grant.capabilities, WriteOrDelete, grant.writeRoots)
}

func canonicalRoots(roots []string) ([]string, error) {
	seen := make(map[string]struct{}, len(roots))
	result := make([]string, 0, len(roots))
	for _, root := range roots {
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

func signWire(identity *governorIdentity, wire grantWire) string {
	wire.AuthTag = ""
	data, err := json.Marshal(wire)
	if err != nil {
		panic(fmt.Sprintf("marshal Authority Grant for authentication: %v", err))
	}
	mac := hmac.New(sha256.New, identity.key[:])
	_, _ = mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyWire(identity *governorIdentity, tag string, wire grantWire) bool {
	want, err := hex.DecodeString(tag)
	if err != nil {
		return false
	}
	wire.AuthTag = ""
	data, err := json.Marshal(wire)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, identity.key[:])
	_, _ = mac.Write(data)
	return hmac.Equal(want, mac.Sum(nil))
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("record must contain exactly one JSON value")
	}
	return nil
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
