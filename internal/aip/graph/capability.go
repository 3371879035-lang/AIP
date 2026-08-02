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
	CandidateID   string   `json:"candidate_id"`
	Version       string   `json:"version"`
	ToolchainPath string   `json:"toolchain_path"`
	Enabled       bool     `json:"enabled"`
	Observed      []string `json:"observed"`
	Failure       string   `json:"failure,omitempty"`
}

type CapabilityStage string

const (
	CapabilityDiscover  CapabilityStage = "discover"
	CapabilityPin       CapabilityStage = "pin"
	CapabilityPreflight CapabilityStage = "preflight"
	CapabilityEnable    CapabilityStage = "enable"
	CapabilityObserve   CapabilityStage = "observe"
)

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
	if strings.TrimSpace(c.Commit) == "" || strings.TrimSpace(c.SHA256) == "" {
		return errors.New("capability must be pinned to a commit and sha256")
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
