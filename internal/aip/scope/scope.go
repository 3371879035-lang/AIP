// Package scope derives a bounded write authority from trusted project evidence.
package scope

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

var ErrScopeExpansionRequired = errors.New("scope expansion required")

type TrustedCommand struct {
	ID      string
	Command string
}

type TrustedContract struct {
	ProjectRoot         string
	SnapshotSHA256      string
	ReadPaths           []string
	WritePaths          []string
	CreatePaths         []string
	Commands            []TrustedCommand
	ProtectedPaths      []string
	VersionControl      string
	CheckpointAvailable bool
}

type Candidate struct {
	ID                  string
	ReadPaths           []string
	WritePaths          []string
	CreatePaths         []string
	CommandIDs          []string
	EvidenceRefs        []string
	DeletesOrMoves      bool
	NetworkPublish      bool
	Migration           bool
	TouchesSecrets      bool
	UsesCredentials     bool
	NetworkDestinations []string
	ExternalSideEffects []string
	ResourceCost        contract.Money
	ResourceCostKnown   bool
}

func Propose(trusted TrustedContract, candidate Candidate) (contract.ScopeProposal, error) {
	root, err := filepath.Abs(strings.TrimSpace(trusted.ProjectRoot))
	if err != nil || root == "" {
		return contract.ScopeProposal{}, fmt.Errorf("invalid project root: %w", err)
	}
	proposal := contract.ScopeProposal{
		Version:        contract.Version,
		ID:             strings.TrimSpace(candidate.ID),
		ProjectRoot:    filepath.Clean(root),
		SnapshotSHA256: strings.TrimSpace(trusted.SnapshotSHA256),
		EvidenceRefs:   contract.NormalizeStrings(candidate.EvidenceRefs),
	}
	proposal.ReadPaths, err = authorizedPaths(root, candidate.ReadPaths, trusted.ReadPaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.WritePaths, err = authorizedPaths(root, candidate.WritePaths, trusted.WritePaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.CreatePaths, err = authorizedPaths(root, candidate.CreatePaths, trusted.CreatePaths)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.CommandIDs, err = authorizedCommands(candidate.CommandIDs, trusted.Commands)
	if err != nil {
		return contract.ScopeProposal{}, err
	}
	proposal.RiskFacts = deriveRiskFacts(proposal, trusted, candidate)
	proposal.Risk = classifyRisk(proposal.RiskFacts)
	return contract.NormalizeScope(proposal), nil
}

func Approve(proposal contract.ScopeProposal, approvedBy, nonce string) (contract.ScopeApproval, error) {
	if len(proposal.BlockedReasons) > 0 {
		return contract.ScopeApproval{}, fmt.Errorf("scope contains unresolved authority violations: %s", strings.Join(proposal.BlockedReasons, "; "))
	}
	hash, err := contract.SHA256(contract.NormalizeScope(proposal))
	if err != nil {
		return contract.ScopeApproval{}, err
	}
	return contract.ScopeApproval{
		Version:        contract.Version,
		ProposalSHA256: hash,
		SnapshotSHA256: proposal.SnapshotSHA256,
		Approved:       true,
		ApprovedBy:     strings.TrimSpace(approvedBy),
		ApprovalNonce:  strings.TrimSpace(nonce),
	}, nil
}

func ValidateApproval(proposal contract.ScopeProposal, approval contract.ScopeApproval, currentSnapshot string) error {
	hash, err := contract.SHA256(contract.NormalizeScope(proposal))
	if err != nil {
		return err
	}
	if !approval.Approved || hash != approval.ProposalSHA256 {
		return errors.New("scope approval does not match proposal")
	}
	if proposal.SnapshotSHA256 != currentSnapshot || approval.SnapshotSHA256 != currentSnapshot {
		return errors.New("scope approval is stale because the project snapshot changed")
	}
	return nil
}

type RouteKind string

const (
	RouteChat    RouteKind = "chat"
	RouteExplore RouteKind = "explore"
	RouteExecute RouteKind = "execute"

	// RouteProgramming and RouteAmbiguousProgramming are retained as source
	// compatibility aliases for historical receipts and older callers. New
	// runtime code speaks in the user-facing chat / explore / execute model.
	RouteProgramming          RouteKind = RouteExecute
	RouteAmbiguousProgramming RouteKind = RouteExplore
)

type RouteDecision struct {
	Kind   RouteKind `json:"kind"`
	Reason string    `json:"reason"`
}

func authorizedPaths(root string, requested, allowed []string) ([]string, error) {
	allow := make(map[string]struct{}, len(allowed))
	for _, value := range allowed {
		path, err := normalizeRelative(root, value)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted path %q: %w", value, err)
		}
		allow[path] = struct{}{}
	}
	result := make([]string, 0, len(requested))
	for _, value := range requested {
		path, err := normalizeRelative(root, value)
		if err != nil {
			return nil, err
		}
		if _, ok := allow[path]; !ok {
			return nil, fmt.Errorf("%w: path %q is not in the trusted scope", ErrScopeExpansionRequired, path)
		}
		result = append(result, path)
	}
	return contract.NormalizeStrings(result), nil
}

func normalizeRelative(root, value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || filepath.IsAbs(value) {
		return "", fmt.Errorf("path must be a non-empty project-relative path: %q", value)
	}
	clean := filepath.Clean(value)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes project root: %q", value)
	}
	abs := filepath.Join(root, clean)
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes project root: %q", value)
	}
	return filepath.ToSlash(rel), nil
}

func authorizedCommands(requested []string, allowed []TrustedCommand) ([]string, error) {
	allow := make(map[string]struct{}, len(allowed))
	for _, command := range allowed {
		allow[strings.TrimSpace(command.ID)] = struct{}{}
	}
	for _, id := range requested {
		if _, ok := allow[strings.TrimSpace(id)]; !ok {
			return nil, fmt.Errorf("%w: command %q is not trusted", ErrScopeExpansionRequired, id)
		}
	}
	return contract.NormalizeStrings(requested), nil
}

func deriveRiskFacts(proposal contract.ScopeProposal, trusted TrustedContract, candidate Candidate) contract.ScopeRiskFacts {
	affected := contract.NormalizeStrings(append(append([]string{}, proposal.WritePaths...), proposal.CreatePaths...))
	external := append([]string{}, candidate.ExternalSideEffects...)
	if candidate.Migration {
		external = append(external, "migration")
	}
	if candidate.NetworkPublish {
		external = append(external, "network_publish")
	}
	reversibility := "unknown"
	if trusted.CheckpointAvailable {
		reversibility = "checkpoint"
	} else if len(proposal.WritePaths) == 0 && !candidate.DeletesOrMoves {
		reversibility = "remove-created-files"
	}
	persistence := "workspace"
	if len(external) > 0 || candidate.NetworkPublish {
		persistence = "external"
	}
	versionControl := strings.TrimSpace(trusted.VersionControl)
	if versionControl == "" {
		versionControl = "unknown"
	}
	return contract.ScopeRiskFacts{
		AffectedPaths: affected, ExistingWriteCount: len(proposal.WritePaths), CreateCount: len(proposal.CreatePaths),
		DeleteOrMove: candidate.DeletesOrMoves, VersionControl: versionControl,
		Reversibility: reversibility, Persistence: persistence,
		NetworkDestinations: contract.NormalizeStrings(candidate.NetworkDestinations),
		DataLeavesMachine:   candidate.NetworkPublish || len(candidate.NetworkDestinations) > 0,
		UsesCredentials:     candidate.TouchesSecrets || candidate.UsesCredentials,
		ResourceCost:        candidate.ResourceCost, ResourceCostKnown: candidate.ResourceCostKnown,
		ExternalSideEffects: contract.NormalizeStrings(external),
	}
}

func classifyRisk(facts contract.ScopeRiskFacts) contract.ScopeRisk {
	if facts.DeleteOrMove || facts.DataLeavesMachine || facts.UsesCredentials || len(facts.ExternalSideEffects) > 0 {
		return contract.ScopeHigh
	}
	if facts.CreateCount > 0 || facts.AffectedPathCount > 1 {
		return contract.ScopeMedium
	}
	return contract.ScopeLow
}

func SortedCommandIDs(commands []TrustedCommand) []string {
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		ids = append(ids, strings.TrimSpace(command.ID))
	}
	sort.Strings(ids)
	return ids
}
