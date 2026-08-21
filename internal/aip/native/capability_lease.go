package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// CapabilityResolver is a Host-owned discovery boundary. It may inspect
// approved metadata sources, but it never receives Builder authority and may
// not download, install, or enable the candidate. A nil resolver is valid:
// the request remains an auditable, deferred capability gap.
type CapabilityResolver interface {
	DiscoverCapability(context.Context, graph.CapabilityLeaseRequest) (graph.CapabilityCandidate, bool, error)
}

// ReadOnlyCapabilityAcquirer is the only path which may materialize a
// third-party capability for the current task. The candidate has already been
// pinned by CapabilityResolver; implementations must not reinterpret the
// model's capability need as a package name or a command. The Host validates
// the returned directory again before it becomes an active lease.
type ReadOnlyCapabilityAcquirer interface {
	MaterializeReadOnlyCapability(context.Context, graph.CapabilityLease) (graph.CapabilityReceipt, error)
}

type capabilityLeaseResolution struct {
	Request   graph.CapabilityLeaseRequest `json:"request"`
	Candidate *graph.CapabilityCandidate   `json:"candidate,omitempty"`
	Lease     *graph.CapabilityLease       `json:"lease,omitempty"`
	Status    string                       `json:"status"`
	Reason    string                       `json:"reason,omitempty"`
}

func (c *Coordinator) resolveTaskCapabilityLease(ctx context.Context, store *aipruntime.SessionStore, request graph.CapabilityLeaseRequest) (capabilityLeaseResolution, error) {
	resolution := capabilityLeaseResolution{Request: request}
	if err := request.Validate(); err != nil {
		return resolution, err
	}
	if c.CapabilityResolver == nil {
		resolution.Status = "discovery-deferred-no-host-resolver"
		resolution.Reason = "No Host capability resolver is configured; no package was searched, downloaded, installed, or exposed to the Builder."
		return resolution, nil
	}

	candidate, found, err := c.CapabilityResolver.DiscoverCapability(ctx, request)
	if err != nil {
		resolution.Status = "discovery-unavailable"
		resolution.Reason = strings.TrimSpace(err.Error())
		return resolution, nil
	}
	if !found {
		resolution.Status = "candidate-not-found"
		resolution.Reason = "Host discovery returned no pinned candidate; no capability was enabled."
		return resolution, nil
	}
	if err := graph.ValidateCapability(candidate); err != nil {
		return resolution, fmt.Errorf("Host capability resolver returned invalid candidate: %w", err)
	}

	toolchainPath, err := c.taskCapabilityToolchainPath(store, request, candidate)
	if err != nil {
		return resolution, err
	}
	lease, err := graph.NewTaskCapabilityLease(
		request.TaskHash,
		request.RevisionHash,
		candidate,
		toolchainPath,
		request.AllowedPaths,
		request.ExpiresAfterNode,
	)
	if err != nil {
		return resolution, err
	}
	lease.EvidenceIDs = append(append([]string(nil), request.EvidenceIDs...), lease.EvidenceIDs...)
	if candidate.Policy != graph.AutoReadOnly || candidate.Source != graph.SourceSkill {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "preflight-user-confirmation-required"
		resolution.Reason = "The pinned candidate is not a documentation-only Skill. It remains disabled until the user separately approves an acquisition and enablement path."
		return resolution, nil
	}
	if c.CapabilityAcquirer == nil {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "acquisition-deferred-no-host-acquirer"
		resolution.Reason = "Pinned read-only Skill metadata passed preflight, but no Host materializer is configured. No package was downloaded, installed, or exposed to a role."
		return resolution, nil
	}
	if err := os.MkdirAll(lease.ToolchainPath, 0o700); err != nil {
		return resolution, fmt.Errorf("create task capability directory: %w", err)
	}
	receipt, acquireErr := c.CapabilityAcquirer.MaterializeReadOnlyCapability(ctx, lease)
	if acquireErr != nil {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "acquisition-failed"
		resolution.Reason = strings.TrimSpace(acquireErr.Error())
		return resolution, nil
	}
	contentHash, files, inspectErr := inspectReadOnlyCapabilityDirectory(lease.ToolchainPath)
	if inspectErr != nil {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "acquisition-rejected"
		resolution.Reason = inspectErr.Error()
		return resolution, nil
	}
	if receipt.ContentSHA256 != contentHash || !sameCapabilityFiles(receipt.Files, files) {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "acquisition-rejected"
		resolution.Reason = "Host capability materializer receipt does not match the isolated read-only file manifest."
		return resolution, nil
	}
	active, activationErr := lease.ActivateReadOnly(receipt)
	if activationErr != nil {
		candidateCopy := candidate
		leaseCopy := lease
		resolution.Candidate = &candidateCopy
		resolution.Lease = &leaseCopy
		resolution.Status = "acquisition-rejected"
		resolution.Reason = activationErr.Error()
		return resolution, nil
	}
	candidateCopy := candidate
	leaseCopy := active
	resolution.Candidate = &candidateCopy
	resolution.Lease = &leaseCopy
	resolution.Status = "active-read-only"
	resolution.Reason = "Pinned documentation-only Skill was materialized in the isolated task toolchain and activated only for this task revision."
	return resolution, nil
}

const (
	maxReadOnlyCapabilityFiles = 64
	maxReadOnlyCapabilityBytes = 2 << 20
)

// inspectReadOnlyCapabilityDirectory enforces the narrow artifact shape that
// can be auto-enabled in AIP v1: a Skill markdown entrypoint plus supporting
// documentation/data. It rejects symlinks, executable payloads, source code,
// and unusual file types before any role can see the lease.
func inspectReadOnlyCapabilityDirectory(root string) (string, []string, error) {
	root, err := filepath.Abs(filepath.Clean(strings.TrimSpace(root)))
	if err != nil || root == "" {
		return "", nil, fmt.Errorf("read-only capability directory must be absolute")
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", nil, fmt.Errorf("read-only capability directory is unavailable: %w", err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("read-only capability path is not a directory")
	}
	type fileRecord struct {
		path string
		hash string
	}
	records := []fileRecord{}
	total := int64(0)
	skillFound := false
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("read-only capability entry escapes its isolated directory")
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("read-only capability may not contain symlink %q", filepath.ToSlash(rel))
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("read-only capability contains unsupported file %q", filepath.ToSlash(rel))
		}
		if !allowedReadOnlyCapabilityFile(rel) {
			return fmt.Errorf("read-only capability contains executable or unsupported file %q", filepath.ToSlash(rel))
		}
		fileInfo, statErr := entry.Info()
		if statErr != nil {
			return statErr
		}
		if fileInfo.Mode().Perm()&0o111 != 0 {
			return fmt.Errorf("read-only capability file is executable %q", filepath.ToSlash(rel))
		}
		total += fileInfo.Size()
		if total > maxReadOnlyCapabilityBytes || len(records) >= maxReadOnlyCapabilityFiles {
			return fmt.Errorf("read-only capability exceeds Host artifact limits")
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			return openErr
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(hasher, io.LimitReader(file, maxReadOnlyCapabilityBytes+1))
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		cleanRel := filepath.ToSlash(rel)
		if cleanRel == "SKILL.md" {
			skillFound = true
		}
		records = append(records, fileRecord{path: cleanRel, hash: hex.EncodeToString(hasher.Sum(nil))})
		return nil
	})
	if walkErr != nil {
		return "", nil, walkErr
	}
	if !skillFound {
		return "", nil, fmt.Errorf("read-only capability requires a root SKILL.md entrypoint")
	}
	sort.Slice(records, func(i, j int) bool { return records[i].path < records[j].path })
	manifest := sha256.New()
	files := make([]string, 0, len(records))
	for _, record := range records {
		_, _ = io.WriteString(manifest, record.path+"\x00"+record.hash+"\n")
		files = append(files, record.path)
	}
	return hex.EncodeToString(manifest.Sum(nil)), files, nil
}

func allowedReadOnlyCapabilityFile(relative string) bool {
	name := strings.ToLower(filepath.Base(relative))
	if name == "license" || name == "notice" || name == "readme" {
		return true
	}
	switch strings.ToLower(filepath.Ext(relative)) {
	case ".md", ".txt", ".json", ".yaml", ".yml", ".toml", ".license":
		return true
	default:
		return false
	}
}

func sameCapabilityFiles(left, right []string) bool {
	left = contract.NormalizeStrings(left)
	right = contract.NormalizeStrings(right)
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if filepath.ToSlash(filepath.Clean(left[index])) != filepath.ToSlash(filepath.Clean(right[index])) {
			return false
		}
	}
	return true
}

func (c *Coordinator) taskCapabilityToolchainPath(store *aipruntime.SessionStore, request graph.CapabilityLeaseRequest, candidate graph.CapabilityCandidate) (string, error) {
	if store == nil {
		return "", fmt.Errorf("capability lease requires a session store")
	}
	base := c.managedToolchainsDir(store.Status.ProjectRoot)
	base, err := filepath.Abs(filepath.Clean(base))
	if err != nil || strings.TrimSpace(base) == "" {
		return "", fmt.Errorf("capability lease requires an absolute isolated toolchain root")
	}
	taskPart := capabilityPathKey(request.TaskHash)
	candidatePart := capabilityPathKey(candidate.ID)
	if taskPart == "" || candidatePart == "" {
		return "", fmt.Errorf("capability lease requires stable task and candidate identifiers")
	}
	path := filepath.Join(base, "aip-capability-leases", taskPart, candidatePart)
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("capability lease path escapes isolated toolchain root")
	}
	return path, nil
}

func capabilityPathKey(value string) string {
	hash := graph.HashJSONOrEmpty(strings.TrimSpace(value))
	if len(hash) < 16 {
		return ""
	}
	return hash[:16]
}

// finalizeTaskCapabilityLease records that an unexpired lease may no longer
// affect a later task. The directory is deliberately not deleted: this code
// never owned a download, and the metadata must remain auditable.
func finalizeTaskCapabilityLease(store *aipruntime.SessionStore, lease *graph.CapabilityLease) error {
	if store == nil || lease == nil {
		return nil
	}
	dormant, err := lease.Expire(graph.CapabilityLeaseDormant)
	if err != nil {
		if _, writeErr := store.WriteJSON("capability-lease-finalization-error.json", struct {
			Error string `json:"error"`
		}{Error: err.Error()}); writeErr != nil {
			return fmt.Errorf("persist capability lease finalization error: %w", writeErr)
		}
		return err
	}
	if _, err := store.WriteJSON("capability-lease-final.json", dormant); err != nil {
		return err
	}
	return store.Record("capability.lease.dormant", "capability-lease-final.json", dormant.ID)
}
