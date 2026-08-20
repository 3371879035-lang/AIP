package graph

import (
	"errors"
	"fmt"
	"strings"
)

type CapabilitySource string

const (
	SourceSkill CapabilitySource = "skill"
	SourceMCP   CapabilitySource = "mcp"
	SourceAgent CapabilitySource = "agent"
)

type CapabilityPolicy string

const (
	AutoReadOnly CapabilityPolicy = "auto-read-only"
	PreflightMCP CapabilityPolicy = "preflight-mcp"
	RequiresUser CapabilityPolicy = "requires-user"
)

type CapabilityCandidate struct {
	ID            string           `json:"id"`
	Source        CapabilitySource `json:"source"`
	Repository    string           `json:"repository"`
	Commit        string           `json:"commit"`
	SHA256        string           `json:"sha256"`
	License       string           `json:"license"`
	Maintenance   string           `json:"maintenance"`
	Permissions   []string         `json:"permissions"`
	Compatibility string           `json:"compatibility"`
	Cost          []string         `json:"cost"`
	Risks         []string         `json:"risks"`
	Policy        CapabilityPolicy `json:"policy"`
}

type CapabilityReceipt struct {
	CandidateID    string   `json:"candidate_id"`
	Version        string   `json:"version"`
	ToolchainPath  string   `json:"toolchain_path"`
	ArtifactSHA256 string   `json:"artifact_sha256,omitempty"`
	ContentSHA256  string   `json:"content_sha256,omitempty"`
	Files          []string `json:"files,omitempty"`
	Enabled        bool     `json:"enabled"`
	Observed       []string `json:"observed"`
	Failure        string   `json:"failure,omitempty"`
}

type CapabilityStage string

const (
	CapabilityDiscover  CapabilityStage = "discover"
	CapabilityPin       CapabilityStage = "pin"
	CapabilityPreflight CapabilityStage = "preflight"
	CapabilityEnable    CapabilityStage = "enable"
	CapabilityObserve   CapabilityStage = "observe"
)

const CapabilityLeaseVersion = "aip.capability-lease/v1"

const CapabilityLeaseRequestVersion = "aip.capability-lease-request/v1"

// CapabilityLeaseRequest is the evidence-bound handoff from an L2 method
// proposal to a Host-owned capability resolver. It intentionally contains a
// need, not a package name or a command: only the Host may select, pin, or
// expose a third-party candidate.
type CapabilityLeaseRequest struct {
	Version          string   `json:"version"`
	ID               string   `json:"id"`
	TaskHash         string   `json:"task_hash"`
	RevisionHash     string   `json:"revision_hash"`
	Need             string   `json:"need"`
	AllowedPaths     []string `json:"allowed_paths,omitempty"`
	ExpiresAfterNode string   `json:"expires_after_node"`
	EvidenceIDs      []string `json:"evidence_ids"`
}

// NewCapabilityLeaseRequest creates a deterministic, task-scoped request.
// It performs no discovery or installation and does not grant a Worker any
// tool authority.
func NewCapabilityLeaseRequest(taskHash, revisionHash, need string, allowedPaths, evidenceIDs []string) (CapabilityLeaseRequest, error) {
	request := CapabilityLeaseRequest{
		Version:          CapabilityLeaseRequestVersion,
		TaskHash:         strings.TrimSpace(taskHash),
		RevisionHash:     strings.TrimSpace(revisionHash),
		Need:             strings.TrimSpace(need),
		AllowedPaths:     normalizedExecutionStrings(allowedPaths),
		ExpiresAfterNode: "deliver",
		EvidenceIDs:      normalizedExecutionStrings(evidenceIDs),
	}
	identity := HashJSONOrEmpty(struct {
		TaskHash     string `json:"task_hash"`
		RevisionHash string `json:"revision_hash"`
		Need         string `json:"need"`
	}{TaskHash: request.TaskHash, RevisionHash: request.RevisionHash, Need: request.Need})
	if len(identity) >= 16 {
		request.ID = "capability-request-" + identity[:16]
	}
	if err := request.Validate(); err != nil {
		return CapabilityLeaseRequest{}, err
	}
	return request, nil
}

func (r CapabilityLeaseRequest) Validate() error {
	if strings.TrimSpace(r.Version) != CapabilityLeaseRequestVersion {
		return fmt.Errorf("unknown capability lease request version %q", r.Version)
	}
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.TaskHash) == "" || strings.TrimSpace(r.RevisionHash) == "" {
		return errors.New("capability lease request requires id, task hash and revision hash")
	}
	if strings.TrimSpace(r.Need) == "" || len([]rune(r.Need)) > 280 || strings.ContainsAny(r.Need, "\r\n") {
		return errors.New("capability lease request requires a single-line need of at most 280 characters")
	}
	if strings.TrimSpace(r.ExpiresAfterNode) == "" {
		return errors.New("capability lease request requires an expiry node")
	}
	if len(r.EvidenceIDs) == 0 {
		return errors.New("capability lease request requires supporting evidence")
	}
	return nil
}

// CapabilityLeaseStatus deliberately distinguishes a vetted candidate from a
// capability that is usable in one task. Nothing becomes reusable merely
// because it was downloaded or happened to help once.
type CapabilityLeaseStatus string

const (
	CapabilityLeasePreflight CapabilityLeaseStatus = "preflight"
	CapabilityLeaseActive    CapabilityLeaseStatus = "active"
	CapabilityLeaseDormant   CapabilityLeaseStatus = "dormant"
	CapabilityLeaseExpired   CapabilityLeaseStatus = "expired"
	CapabilityLeaseRevoked   CapabilityLeaseStatus = "revoked"
)

// CapabilityLease grants a pinned third-party capability only to a single
// frozen task revision. It is Host-owned metadata: a model cannot widen its
// paths, revive it for another task, or turn it into a global installation.
type CapabilityLease struct {
	Version          string                `json:"version"`
	ID               string                `json:"id"`
	TaskHash         string                `json:"task_hash"`
	RevisionHash     string                `json:"revision_hash"`
	Candidate        CapabilityCandidate   `json:"candidate"`
	ToolchainPath    string                `json:"toolchain_path"`
	AllowedPaths     []string              `json:"allowed_paths,omitempty"`
	ExpiresAfterNode string                `json:"expires_after_node"`
	Status           CapabilityLeaseStatus `json:"status"`
	Receipt          *CapabilityReceipt    `json:"receipt,omitempty"`
	EvidenceIDs      []string              `json:"evidence_ids,omitempty"`
}

// NewTaskCapabilityLease creates only a preflight lease. Enablement requires
// a later Host observation; this constructor never downloads, installs, or
// executes third-party code.
func NewTaskCapabilityLease(taskHash, revisionHash string, candidate CapabilityCandidate, toolchainPath string, allowedPaths []string, expiresAfterNode string) (CapabilityLease, error) {
	preflight, err := PreflightCapability(candidate, toolchainPath)
	if err != nil {
		return CapabilityLease{}, err
	}
	lease := CapabilityLease{
		Version:          CapabilityLeaseVersion,
		ID:               "lease-" + strings.TrimSpace(candidate.ID),
		TaskHash:         strings.TrimSpace(taskHash),
		RevisionHash:     strings.TrimSpace(revisionHash),
		Candidate:        candidate,
		ToolchainPath:    strings.TrimSpace(toolchainPath),
		AllowedPaths:     normalizedExecutionStrings(allowedPaths),
		ExpiresAfterNode: strings.TrimSpace(expiresAfterNode),
		Status:           CapabilityLeasePreflight,
		Receipt:          preflight.Receipt,
		EvidenceIDs:      []string{"capability-preflight"},
	}
	if err := lease.Validate(); err != nil {
		return CapabilityLease{}, err
	}
	return lease, nil
}

func (l CapabilityLease) Validate() error {
	if strings.TrimSpace(l.Version) != CapabilityLeaseVersion {
		return fmt.Errorf("unknown capability lease version %q", l.Version)
	}
	if strings.TrimSpace(l.ID) == "" || strings.TrimSpace(l.TaskHash) == "" || strings.TrimSpace(l.RevisionHash) == "" {
		return errors.New("capability lease requires id, task hash and revision hash")
	}
	if err := ValidateCapability(l.Candidate); err != nil {
		return err
	}
	if strings.TrimSpace(l.ToolchainPath) == "" || strings.ContainsAny(l.ToolchainPath, "\r\n") || strings.EqualFold(strings.TrimSpace(l.ToolchainPath), "global") {
		return errors.New("capability lease requires an isolated toolchain path")
	}
	if strings.TrimSpace(l.ExpiresAfterNode) == "" {
		return errors.New("capability lease requires an expiry node")
	}
	switch l.Status {
	case CapabilityLeasePreflight, CapabilityLeaseActive, CapabilityLeaseDormant, CapabilityLeaseExpired, CapabilityLeaseRevoked:
	default:
		return fmt.Errorf("unknown capability lease status %q", l.Status)
	}
	if l.Receipt != nil && strings.TrimSpace(l.Receipt.CandidateID) != "" && l.Receipt.CandidateID != l.Candidate.ID {
		return errors.New("capability lease receipt does not match candidate")
	}
	if l.Status == CapabilityLeaseActive {
		if l.Candidate.Source != SourceSkill || l.Candidate.Policy != AutoReadOnly {
			return errors.New("active capability lease must be a Host-verified read-only Skill")
		}
		if l.Receipt == nil || !l.Receipt.Enabled || l.Receipt.CandidateID != l.Candidate.ID || l.Receipt.ToolchainPath != l.ToolchainPath || l.Receipt.Version != l.Candidate.Commit || l.Receipt.ArtifactSHA256 != l.Candidate.SHA256 || !validSHA256(l.Receipt.ContentSHA256) || len(l.Receipt.Files) == 0 {
			return errors.New("active capability lease requires a complete Host-enabled receipt")
		}
	}
	return nil
}

// CanUse binds a lease to exactly one current task revision and an active
// Host-issued receipt. A dormant old lease is intentionally not a cache hit.
func (l CapabilityLease) CanUse(taskHash, revisionHash string) bool {
	return l.Validate() == nil &&
		l.Status == CapabilityLeaseActive &&
		l.TaskHash == strings.TrimSpace(taskHash) &&
		l.RevisionHash == strings.TrimSpace(revisionHash)
}

// ActivateReadOnly turns a preflight lease into a usable lease only after a
// Host-owned materializer has fetched a pinned, documentation-only Skill into
// the exact task-local directory. It deliberately refuses MCPs, scripts and
// every candidate which would need user approval.
func (l CapabilityLease) ActivateReadOnly(receipt CapabilityReceipt) (CapabilityLease, error) {
	if err := l.Validate(); err != nil {
		return CapabilityLease{}, err
	}
	if l.Status != CapabilityLeasePreflight {
		return CapabilityLease{}, errors.New("only a preflight capability lease may be activated")
	}
	if l.Candidate.Source != SourceSkill || l.Candidate.Policy != AutoReadOnly {
		return CapabilityLease{}, errors.New("only an auto-read-only Skill lease may be activated without user confirmation")
	}
	receipt.CandidateID = strings.TrimSpace(receipt.CandidateID)
	receipt.Version = strings.TrimSpace(receipt.Version)
	receipt.ToolchainPath = strings.TrimSpace(receipt.ToolchainPath)
	receipt.ArtifactSHA256 = strings.TrimSpace(receipt.ArtifactSHA256)
	receipt.ContentSHA256 = strings.TrimSpace(receipt.ContentSHA256)
	receipt.Files = normalizedExecutionStrings(receipt.Files)
	receipt.Observed = normalizedExecutionStrings(receipt.Observed)
	if !receipt.Enabled || receipt.CandidateID != l.Candidate.ID || receipt.ToolchainPath != l.ToolchainPath {
		return CapabilityLease{}, errors.New("read-only capability receipt does not match the preflight lease")
	}
	if receipt.Version == "" || receipt.Version != l.Candidate.Commit {
		return CapabilityLease{}, errors.New("read-only capability receipt version does not match the pinned candidate")
	}
	if receipt.ArtifactSHA256 != l.Candidate.SHA256 || !validSHA256(receipt.ArtifactSHA256) {
		return CapabilityLease{}, errors.New("read-only capability artifact hash does not match the pinned candidate")
	}
	if !validSHA256(receipt.ContentSHA256) || len(receipt.Files) == 0 {
		return CapabilityLease{}, errors.New("read-only capability receipt requires a verified content hash and file manifest")
	}
	l.Status = CapabilityLeaseActive
	l.Receipt = &receipt
	if err := l.Validate(); err != nil {
		return CapabilityLease{}, err
	}
	return l, nil
}

// Expire makes a completed task's capability dormant. The metadata remains
// auditable, but future tasks must explicitly request and preflight a new
// lease rather than inheriting it.
func (l CapabilityLease) Expire(status CapabilityLeaseStatus) (CapabilityLease, error) {
	if status != CapabilityLeaseDormant && status != CapabilityLeaseExpired && status != CapabilityLeaseRevoked {
		return CapabilityLease{}, fmt.Errorf("invalid capability lease expiry status %q", status)
	}
	l.Status = status
	if l.Receipt != nil {
		copy := *l.Receipt
		copy.Enabled = false
		l.Receipt = &copy
	}
	if err := l.Validate(); err != nil {
		return CapabilityLease{}, err
	}
	return l, nil
}

// CapabilityAcquisitionGraph is intentionally a policy record, not a package
// installer. The host may advance it only after validating the candidate and
// placing artifacts in an isolated toolchain directory.
type CapabilityAcquisitionGraph struct {
	Candidate    CapabilityCandidate `json:"candidate"`
	Stage        CapabilityStage     `json:"stage"`
	ToolchainDir string              `json:"toolchain_dir"`
	Receipt      *CapabilityReceipt  `json:"receipt,omitempty"`
}

func (g CapabilityAcquisitionGraph) Validate() error {
	if err := ValidateCapability(g.Candidate); err != nil {
		return err
	}
	if strings.TrimSpace(g.ToolchainDir) == "" {
		return errors.New("capability toolchain directory is required")
	}
	if strings.ContainsAny(g.ToolchainDir, "\r\n") || strings.EqualFold(strings.TrimSpace(g.ToolchainDir), "global") {
		return errors.New("capability toolchain directory is not isolated")
	}
	switch g.Stage {
	case CapabilityDiscover, CapabilityPin, CapabilityPreflight, CapabilityEnable, CapabilityObserve:
		return nil
	default:
		return fmt.Errorf("unknown capability stage %q", g.Stage)
	}
}

func ValidateCapability(c CapabilityCandidate) error {
	if strings.TrimSpace(c.ID) == "" || c.Source == "" || strings.TrimSpace(c.Repository) == "" {
		return errors.New("capability candidate requires id, source and repository")
	}
	if strings.TrimSpace(c.Commit) == "" {
		return errors.New("capability must be pinned to a commit")
	}
	if !validSHA256(c.SHA256) {
		return errors.New("capability must include a 64-character hexadecimal sha256")
	}
	if strings.TrimSpace(c.License) == "" {
		return errors.New("capability license is required")
	}
	if c.Policy == "" {
		return errors.New("capability policy is required")
	}
	for _, permission := range c.Permissions {
		if permission == "secret" || permission == "external-write" || permission == "unrestricted-path" {
			if c.Policy != RequiresUser {
				return fmt.Errorf("capability permission %q requires user confirmation", permission)
			}
		}
	}
	return nil
}

func validSHA256(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !(r >= '0' && r <= '9') && !(r >= 'a' && r <= 'f') && !(r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func AcquirePolicy(c CapabilityCandidate) CapabilityPolicy {
	for _, permission := range c.Permissions {
		if permission == "secret" || permission == "external-write" || permission == "unrestricted-path" {
			return RequiresUser
		}
	}
	if c.Source == SourceSkill && len(c.Permissions) == 0 {
		return AutoReadOnly
	}
	return PreflightMCP
}

// PreflightCapability records the mechanical checks that must happen before a
// third-party capability is downloaded, installed, or exposed to a worker.
// It intentionally performs no filesystem mutation, process launch, network
// access, or enablement. Those later stages require their own evidence.
func PreflightCapability(candidate CapabilityCandidate, toolchainDir string) (CapabilityAcquisitionGraph, error) {
	expected := AcquirePolicy(candidate)
	if candidate.Policy != expected {
		return CapabilityAcquisitionGraph{}, fmt.Errorf("capability policy %q does not match required policy %q", candidate.Policy, expected)
	}
	acquisition := CapabilityAcquisitionGraph{
		Candidate: candidate, Stage: CapabilityPreflight, ToolchainDir: toolchainDir,
	}
	if err := acquisition.Validate(); err != nil {
		return CapabilityAcquisitionGraph{}, err
	}
	receipt := &CapabilityReceipt{
		CandidateID:   candidate.ID,
		ToolchainPath: toolchainDir,
		Enabled:       false,
		Observed: []string{
			"metadata-validated",
			"policy-validated",
			"no-download-or-install-performed",
		},
	}
	if expected == RequiresUser {
		receipt.Failure = "user-confirmation-required"
	}
	acquisition.Receipt = receipt
	return acquisition, nil
}
