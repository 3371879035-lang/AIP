package outcome

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/workspacelease"
)

type DeliveryJournal interface {
	SaveDelivery(context.Context, DeliveryRecord, DeliveryRecord) error
}

type ApplyManager struct {
	stateRoot     string
	lockRoot      string
	journal       DeliveryJournal
	afterMutation func()
}

var errApplicationPathConflict = errors.New("Delivery path conflicts with the current source topology")
var errApplicationAncestorMissing = errors.New("Delivery path ancestor is missing")

func NewApplyManager(stateRoot string, journal DeliveryJournal) (*ApplyManager, error) {
	if journal == nil {
		return nil, fmt.Errorf("Delivery journal is required")
	}
	root, err := filepath.Abs(strings.TrimSpace(stateRoot))
	if err != nil || strings.TrimSpace(stateRoot) == "" {
		return nil, fmt.Errorf("AIP apply state root is required")
	}
	root = filepath.Clean(root)
	for _, path := range []string{root, filepath.Join(root, "delivery-backups"), filepath.Join(root, "workspace-leases")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
	}
	return &ApplyManager{stateRoot: root, lockRoot: filepath.Join(root, "workspace-leases"), journal: journal}, nil
}

func (m *ApplyManager) Apply(ctx context.Context, governor *Governor, run work.RunRecord, attempt work.AttemptRecord, candidate work.Candidate, grant authority.Grant, delivery DeliveryRecord) (DeliveryRecord, error) {
	if m == nil || governor == nil || m.journal == nil {
		return DeliveryRecord{}, fmt.Errorf("AIP Delivery application is unavailable")
	}
	if run.SourceWorkspace() == "" {
		return DeliveryRecord{}, fmt.Errorf("Delivery application requires an authenticated Run source workspace")
	}
	if delivery.Status() == Delivered {
		return delivery, nil
	}
	if delivery.RunID() != run.ID() || delivery.RunLineageID() != run.LineageID() || delivery.AttemptID() != attempt.ID() ||
		delivery.CandidateID() != candidate.ID() || delivery.CandidateHash() != attempt.CandidateHash() ||
		delivery.CandidatePath() != candidate.WorkspacePath() || delivery.DestinationPath() != candidate.SourcePath() {
		return DeliveryRecord{}, fmt.Errorf("Delivery does not identify this sealed candidate and destination")
	}
	if delivery.DestinationPath() != run.SourceWorkspace() {
		return DeliveryRecord{}, fmt.Errorf("Delivery destination differs from the Run source workspace")
	}
	if err := authority.ValidateForRun(grant, run); err != nil {
		return DeliveryRecord{}, err
	}
	if err := work.ValidateSealedCandidate(run, attempt, candidate); err != nil {
		return DeliveryRecord{}, err
	}
	current := delivery
	if current.version == 1 {
		changes, err := work.CandidateChanges(run, attempt, candidate)
		if err != nil {
			return DeliveryRecord{}, err
		}
		planned, err := governor.PlanApplication(current, changes)
		if err != nil {
			return DeliveryRecord{}, err
		}
		if err := validateApplicationAuthority(grant, planned); err != nil {
			return DeliveryRecord{}, err
		}
		if err := m.journal.SaveDelivery(ctx, current, planned); err != nil {
			return DeliveryRecord{}, err
		}
		current = planned
	} else if err := validateApplicationAuthority(grant, current); err != nil {
		return DeliveryRecord{}, err
	}
	lease, err := workspacelease.New(current.destinationPath, m.lockRoot, nil)
	if err != nil {
		return current, err
	}
	lease.BeginRun()
	defer lease.EndRun()
	if err := lease.AcquireWrite(ctx); err != nil {
		return current, err
	}
	destinationRoot, err := openApplicationRoot(current.destinationPath)
	if err != nil {
		return current, err
	}
	defer destinationRoot.Close()
	current, err = m.recoverObservedApplicationItems(ctx, governor, current, destinationRoot)
	if err != nil {
		return current, err
	}
	current, err = m.reconcileAppliedItems(ctx, governor, current, destinationRoot, "source changed after this Delivery item was applied")
	if err != nil {
		return current, err
	}
	for index := range current.applicationItems {
		if err := ctx.Err(); err != nil {
			return current, err
		}
		if current.applicationItems[index].State == ApplicationApplied {
			continue
		}
		current, err = m.applyApplicationItem(ctx, governor, current, index, candidate, destinationRoot)
		if err != nil {
			return current, err
		}
	}
	for _, item := range current.applicationItems {
		if item.State != ApplicationApplied {
			return current, nil
		}
	}
	current, err = m.reconcileAppliedItems(ctx, governor, current, destinationRoot, "source changed before Delivery confirmation")
	if err != nil {
		return current, err
	}
	for _, item := range current.applicationItems {
		if item.State != ApplicationApplied {
			return current, nil
		}
	}
	delivered, err := governor.ConfirmDelivery(current)
	if err != nil {
		return current, err
	}
	if err := m.journal.SaveDelivery(ctx, current, delivered); err != nil {
		return current, err
	}
	return delivered, nil
}

func (m *ApplyManager) recoverObservedApplicationItems(ctx context.Context, governor *Governor, current DeliveryRecord, destination *os.Root) (DeliveryRecord, error) {
	for index, item := range current.applicationItems {
		if item.State != ApplicationPending {
			continue
		}
		relation, err := currentApplicationRelation(destination, item)
		if err != nil {
			return current, err
		}
		if relation != "candidate" {
			continue
		}
		current, err = m.recordApplicationItem(ctx, governor, current, index, ApplicationApplied, "source already contains the authenticated candidate bytes")
		if err != nil {
			return current, err
		}
	}
	return current, nil
}

func validateApplicationAuthority(grant authority.Grant, delivery DeliveryRecord) error {
	if !grant.Allows(authority.WriteOrDelete) {
		return fmt.Errorf("current AIP Authority does not permit applying this Delivery")
	}
	for _, item := range delivery.ApplicationItems() {
		if !grant.AllowsPlannedWritePath(delivery.DestinationPath(), item.Path) {
			return fmt.Errorf("current AIP Authority does not permit Delivery path %q", item.Path)
		}
	}
	return nil
}

func (m *ApplyManager) applyApplicationItem(ctx context.Context, governor *Governor, current DeliveryRecord, index int, candidate work.Candidate, destination *os.Root) (DeliveryRecord, error) {
	item := current.applicationItems[index]
	itemRoot, leaf, closeItem, err := openDirectApplicationParent(destination, item.Path)
	if err != nil {
		if errors.Is(err, errApplicationAncestorMissing) && (item.Kind == work.ChangeDelete || item.Kind == work.ChangeDeleteDirectory) {
			return m.recordApplicationItem(ctx, governor, current, index, ApplicationApplied, "source already contains the authenticated candidate deletion")
		}
		if errors.Is(err, errApplicationPathConflict) {
			if item.State == ApplicationConflicted {
				return current, nil
			}
			return m.recordApplicationItem(ctx, governor, current, index, ApplicationConflicted, err.Error())
		}
		return current, err
	}
	defer closeItem()
	scoped := item
	scoped.Path = filepath.ToSlash(leaf)
	guard := ""
	guarded := false
	if item.Kind == work.ChangeUpdate || item.Kind == work.ChangeDelete || item.Kind == work.ChangeDeleteDirectory {
		guard = filepath.Base(applicationGuardPath(current.ID(), index, item.Path))
		if _, guardErr := itemRoot.Lstat(guard); guardErr == nil {
			guarded = true
		} else if !os.IsNotExist(guardErr) {
			return current, guardErr
		}
	}
	relation, err := sourceRelation(itemRoot, scoped)
	if err != nil {
		return current, err
	}
	if relation == "candidate" && !guarded {
		return m.recordApplicationItem(ctx, governor, current, index, ApplicationApplied, "source already contains the authenticated candidate bytes")
	}
	if relation != "baseline" && !guarded {
		if item.State == ApplicationConflicted {
			return current, nil
		}
		return m.recordApplicationItem(ctx, governor, current, index, ApplicationConflicted, "source changed after the Run baseline was captured")
	}
	if item.State == ApplicationConflicted {
		current, err = m.recordApplicationItem(ctx, governor, current, index, ApplicationPending, "source returned to the authenticated baseline")
		if err != nil {
			return current, err
		}
		item = current.applicationItems[index]
		scoped = item
		scoped.Path = filepath.ToSlash(leaf)
	}
	if (item.Kind == work.ChangeUpdate || item.Kind == work.ChangeDelete) && item.BackupPath == "" {
		backup, err := m.backup(current.ID(), itemRoot, scoped, item.Path)
		if err != nil {
			return current, err
		}
		prepared, err := governor.PrepareApplicationItem(current, index, backup)
		if err != nil {
			return current, err
		}
		if err := m.journal.SaveDelivery(ctx, current, prepared); err != nil {
			return current, err
		}
		current = prepared
		item = current.applicationItems[index]
	}
	conflicted, err := applyItem(itemRoot, leaf, candidate, item, guard)
	if err != nil {
		return current, err
	}
	if conflicted {
		return m.recordApplicationItem(ctx, governor, current, index, ApplicationConflicted, "source changed at the Delivery publication boundary")
	}
	if m.afterMutation != nil {
		m.afterMutation()
	}
	if err := ctx.Err(); err != nil {
		return current, err
	}
	return m.recordApplicationItem(ctx, governor, current, index, ApplicationApplied, "authenticated candidate change applied")
}

func (m *ApplyManager) recordApplicationItem(ctx context.Context, governor *Governor, current DeliveryRecord, index int, state ApplicationState, detail string) (DeliveryRecord, error) {
	next, err := governor.RecordApplicationItem(current, index, state, detail)
	if err != nil {
		return current, err
	}
	if err := m.journal.SaveDelivery(ctx, current, next); err != nil {
		return current, err
	}
	return next, nil
}

func openDirectApplicationParent(root *os.Root, path string) (*os.Root, string, func(), error) {
	clean := filepath.Clean(filepath.FromSlash(path))
	if !filepath.IsLocal(clean) || clean == "." {
		return nil, "", func() {}, fmt.Errorf("Delivery path is not local: %q", path)
	}
	current := root
	owned := false
	closeCurrent := func() {
		if owned {
			_ = current.Close()
		}
	}
	dir := filepath.Dir(clean)
	if dir == "." {
		return current, filepath.Base(clean), closeCurrent, nil
	}
	for _, component := range strings.Split(dir, string(os.PathSeparator)) {
		info, err := current.Lstat(component)
		if os.IsNotExist(err) {
			closeCurrent()
			return nil, "", func() {}, fmt.Errorf("%w: %w %q", errApplicationPathConflict, errApplicationAncestorMissing, component)
		}
		if err != nil {
			closeCurrent()
			return nil, "", func() {}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			closeCurrent()
			return nil, "", func() {}, fmt.Errorf("Delivery path has a linked ancestor %q", component)
		}
		if !info.IsDir() {
			closeCurrent()
			return nil, "", func() {}, fmt.Errorf("%w: non-directory ancestor %q", errApplicationPathConflict, component)
		}
		next, err := current.OpenRoot(component)
		if err != nil {
			closeCurrent()
			return nil, "", func() {}, fmt.Errorf("%w: ancestor %q changed while opening", errApplicationPathConflict, component)
		}
		opened, err := next.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			_ = next.Close()
			closeCurrent()
			return nil, "", func() {}, fmt.Errorf("%w: ancestor %q changed while opening", errApplicationPathConflict, component)
		}
		closeCurrent()
		current = next
		owned = true
	}
	return current, filepath.Base(clean), closeCurrent, nil
}

func currentApplicationRelation(destination *os.Root, item ApplicationItem) (string, error) {
	itemRoot, leaf, closeItem, err := openDirectApplicationParent(destination, item.Path)
	if err != nil {
		if errors.Is(err, errApplicationAncestorMissing) && (item.Kind == work.ChangeDelete || item.Kind == work.ChangeDeleteDirectory) {
			return "candidate", nil
		}
		if errors.Is(err, errApplicationPathConflict) {
			return "conflict", nil
		}
		return "", err
	}
	defer closeItem()
	scoped := item
	scoped.Path = filepath.ToSlash(leaf)
	return sourceRelation(itemRoot, scoped)
}

func (m *ApplyManager) reconcileAppliedItems(ctx context.Context, governor *Governor, current DeliveryRecord, destination *os.Root, detail string) (DeliveryRecord, error) {
	for _, index := range effectiveAppliedItemIndices(current.applicationItems) {
		relation, err := currentApplicationRelation(destination, current.applicationItems[index])
		if err != nil {
			return current, err
		}
		if relation == "candidate" {
			continue
		}
		current, err = m.recordApplicationItem(ctx, governor, current, index, ApplicationConflicted, detail)
		if err != nil {
			return current, err
		}
	}
	return current, nil
}

func effectiveAppliedItemIndices(items []ApplicationItem) []int {
	latest := make(map[string]int)
	for index, item := range items {
		if item.State == ApplicationApplied {
			latest[filepath.ToSlash(filepath.Clean(filepath.FromSlash(item.Path)))] = index
		}
	}
	indices := make([]int, 0, len(latest))
	for path, index := range latest {
		suppressed := false
		for parent := filepath.ToSlash(filepath.Dir(filepath.FromSlash(path))); parent != "."; parent = filepath.ToSlash(filepath.Dir(filepath.FromSlash(parent))) {
			parentIndex, ok := latest[parent]
			if !ok {
				continue
			}
			switch items[parentIndex].Kind {
			case work.ChangeCreateDirectory:
			default:
				suppressed = true
			}
			break
		}
		if !suppressed {
			indices = append(indices, index)
		}
	}
	sort.Ints(indices)
	return indices
}

func openApplicationRoot(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("Delivery destination must be a direct directory")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		_ = root.Close()
		return nil, fmt.Errorf("Delivery destination changed while opening")
	}
	return root, nil
}

func sourceRelation(root *os.Root, item ApplicationItem) (string, error) {
	path := filepath.FromSlash(item.Path)
	info, err := root.Lstat(path)
	if os.IsNotExist(err) {
		if item.Kind == work.ChangeCreate || item.Kind == work.ChangeCreateDirectory {
			return "baseline", nil
		}
		if item.Kind == work.ChangeDelete || item.Kind == work.ChangeDeleteDirectory {
			return "candidate", nil
		}
		return "conflict", nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return "conflict", err
	}
	if item.Kind == work.ChangeCreateDirectory || item.Kind == work.ChangeDeleteDirectory {
		if !info.IsDir() {
			return "conflict", nil
		}
		if item.Kind == work.ChangeCreateDirectory && info.Mode().Perm() == os.FileMode(item.Mode).Perm() {
			return "candidate", nil
		}
		if item.Kind == work.ChangeDeleteDirectory && info.Mode().Perm() == os.FileMode(item.BaselineMode).Perm() {
			return "baseline", nil
		}
		return "conflict", nil
	}
	if !info.Mode().IsRegular() {
		return "conflict", nil
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return "", err
	}
	hash := digest(data)
	if item.Kind != work.ChangeDelete && hash == item.CandidateHash && info.Mode().Perm() == os.FileMode(item.Mode).Perm() {
		return "candidate", nil
	}
	if item.Kind != work.ChangeCreate && hash == item.BaselineHash && info.Mode().Perm() == os.FileMode(item.BaselineMode).Perm() {
		return "baseline", nil
	}
	return "conflict", nil
}

func (m *ApplyManager) backup(deliveryID string, source *os.Root, item ApplicationItem, identityPath string) (string, error) {
	data, err := source.ReadFile(filepath.FromSlash(item.Path))
	if err != nil || digest(data) != item.BaselineHash {
		return "", fmt.Errorf("source changed before backup")
	}
	pathKey := sha256.Sum256([]byte(identityPath))
	path := filepath.Join(m.stateRoot, "delivery-backups", deliveryID, fmt.Sprintf("%x.bak", pathKey))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if existing, err := os.ReadFile(path); err == nil {
		if digest(existing) != item.BaselineHash {
			return "", fmt.Errorf("existing Delivery backup does not match baseline")
		}
		return filepath.Clean(path), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	token := make([]byte, 16)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	staging := filepath.Join(filepath.Dir(path), fmt.Sprintf(".aip-backup-%x", token))
	file, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(staging)
		return "", err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		_ = os.Remove(staging)
		return "", err
	}
	if err := os.Link(staging, path); err != nil {
		_ = os.Remove(staging)
		return "", err
	}
	if err := os.Remove(staging); err != nil {
		return "", err
	}
	return filepath.Clean(path), nil
}

func applyItem(destination *os.Root, path string, candidate work.Candidate, item ApplicationItem, guard string) (bool, error) {
	if item.Kind == work.ChangeCreateDirectory {
		if err := destination.Mkdir(path, os.FileMode(item.Mode).Perm()); err != nil {
			return true, nil
		}
		if err := destination.Chmod(path, os.FileMode(item.Mode).Perm()); err != nil {
			_ = destination.Remove(path)
			return false, err
		}
		return false, nil
	}
	if item.Kind == work.ChangeDeleteDirectory {
		return publishGuardedDirectoryDelete(destination, path, guard, item)
	}
	if item.Kind == work.ChangeDelete {
		return publishGuardedExisting(destination, "", path, guard, item)
	}
	data, mode, err := work.ReadCandidateChange(candidate, work.CandidateChange{
		Path: item.Path, Kind: item.Kind, BaselineHash: item.BaselineHash,
		CandidateHash: item.CandidateHash, Mode: item.Mode,
	})
	if err != nil {
		return false, err
	}
	parent := filepath.Dir(path)
	if parent != "." {
		if err := destination.MkdirAll(parent, 0o700); err != nil {
			return false, err
		}
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return false, err
	}
	staging := filepath.Join(parent, fmt.Sprintf(".aip-apply-%x", token[:]))
	file, err := destination.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return false, err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = destination.Remove(staging)
		return false, err
	}
	if err := errors.Join(file.Sync(), file.Chmod(mode), file.Close()); err != nil {
		_ = destination.Remove(staging)
		return false, err
	}
	if item.Kind == work.ChangeUpdate {
		return publishGuardedExisting(destination, staging, path, guard, item)
	}
	return false, publishApplicationFile(destination, staging, path, item.Kind)
}

func publishGuardedDirectoryDelete(destination *os.Root, path, guard string, item ApplicationItem) (bool, error) {
	guarded, err := guardMatchesBaselineDirectory(destination, guard, item)
	if err != nil {
		if !os.IsNotExist(err) {
			return false, err
		}
		if err := destination.Rename(path, guard); err != nil {
			return true, nil
		}
		guarded, err = guardMatchesBaselineDirectory(destination, guard, item)
		if err != nil {
			return false, err
		}
	}
	if !guarded {
		if _, pathErr := destination.Lstat(path); os.IsNotExist(pathErr) {
			if restoreErr := destination.Rename(guard, path); restoreErr != nil {
				return false, fmt.Errorf("restore source after guarded directory conflict: %w", restoreErr)
			}
		} else if pathErr != nil {
			return false, pathErr
		} else {
			return false, fmt.Errorf("guarded directory conflict preserved at %q", guard)
		}
		return true, nil
	}
	if _, pathErr := destination.Lstat(path); pathErr == nil {
		if err := destination.Remove(guard); err != nil {
			return false, err
		}
		return true, nil
	} else if !os.IsNotExist(pathErr) {
		return false, pathErr
	}
	if err := destination.Remove(guard); err != nil {
		return false, err
	}
	return false, nil
}

func guardMatchesBaselineDirectory(destination *os.Root, guard string, item ApplicationItem) (bool, error) {
	info, err := destination.Lstat(guard)
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != os.FileMode(item.BaselineMode).Perm() {
		return false, nil
	}
	directory, err := destination.Open(guard)
	if err != nil {
		return false, err
	}
	_, readErr := directory.ReadDir(1)
	closeErr := directory.Close()
	if readErr == io.EOF {
		return true, closeErr
	}
	if readErr != nil {
		return false, errors.Join(readErr, closeErr)
	}
	return false, closeErr
}

func applicationGuardPath(deliveryID string, index int, path string) string {
	value := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", deliveryID, index, path)))
	return filepath.Join(filepath.Dir(filepath.FromSlash(path)), fmt.Sprintf(".aip-guard-%x", value[:12]))
}

func publishGuardedExisting(destination *os.Root, staging, path, guard string, item ApplicationItem) (bool, error) {
	guarded, err := guardMatchesBaseline(destination, guard, item)
	if err != nil {
		if !os.IsNotExist(err) {
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return false, err
		}
		if err := destination.Rename(path, guard); err != nil {
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return true, nil
		}
		guarded, err = guardMatchesBaseline(destination, guard, item)
		if err != nil {
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return false, err
		}
	}
	if !guarded {
		if staging != "" {
			_ = destination.Remove(staging)
		}
		_ = restoreGuard(destination, guard, path)
		return true, nil
	}
	_, pathErr := destination.Lstat(path)
	if pathErr != nil && !os.IsNotExist(pathErr) {
		if staging != "" {
			_ = destination.Remove(staging)
		}
		return false, pathErr
	}
	if pathErr == nil {
		relationItem := item
		relationItem.Path = filepath.ToSlash(path)
		relation, relationErr := sourceRelation(destination, relationItem)
		if relationErr != nil {
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return false, relationErr
		}
		if relation == "candidate" {
			_ = destination.Remove(guard)
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return false, nil
		}
		if relation != "baseline" {
			_ = destination.Remove(guard)
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return true, nil
		}
		// A prior recovery restored the baseline while retaining its guard.
		_ = destination.Remove(guard)
		if err := destination.Rename(path, guard); err != nil {
			if staging != "" {
				_ = destination.Remove(staging)
			}
			return true, nil
		}
	}
	if item.Kind == work.ChangeDelete {
		if err := destination.Remove(guard); err != nil {
			return false, err
		}
		return false, nil
	}
	if err := destination.Link(staging, path); err != nil {
		_ = destination.Remove(staging)
		if _, pathErr := destination.Lstat(path); os.IsNotExist(pathErr) {
			if restoreErr := restoreGuard(destination, guard, path); restoreErr != nil {
				return false, fmt.Errorf("restore source after failed Delivery publication: %w", restoreErr)
			}
		} else if pathErr != nil {
			return false, pathErr
		} else {
			_ = destination.Remove(guard)
		}
		return true, nil
	}
	_ = destination.Remove(staging)
	_ = destination.Remove(guard)
	return false, nil
}

func guardMatchesBaseline(destination *os.Root, guard string, item ApplicationItem) (bool, error) {
	info, err := destination.Lstat(guard)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false, nil
	}
	data, err := destination.ReadFile(guard)
	if err != nil {
		return false, err
	}
	return digest(data) == item.BaselineHash && info.Mode().Perm() == os.FileMode(item.BaselineMode).Perm(), nil
}

func restoreGuard(destination *os.Root, guard, path string) error {
	if err := destination.Link(guard, path); err != nil {
		if _, pathErr := destination.Lstat(path); !os.IsNotExist(pathErr) {
			if pathErr != nil {
				return pathErr
			}
			return fmt.Errorf("source path already exists while restoring Delivery guard")
		}
		if renameErr := destination.Rename(guard, path); renameErr != nil {
			return errors.Join(err, renameErr)
		}
		return nil
	}
	return destination.Remove(guard)
}

func publishApplicationFile(destination *os.Root, staging, path string, kind work.ChangeKind) error {
	if kind == work.ChangeCreate {
		// A hard link is the rooted equivalent of O_EXCL publication: if a
		// concurrent writer creates path after conflict detection, that writer
		// wins and its bytes are never replaced.
		if err := destination.Link(staging, path); err != nil {
			_ = destination.Remove(staging)
			return fmt.Errorf("publish Delivery create without replacement: %w", err)
		}
		if err := destination.Remove(staging); err != nil {
			return nil
		}
		return nil
	}
	if err := destination.Rename(staging, path); err != nil {
		// Never remove path as a fallback. A failed replacement must leave the
		// source version intact so restart can retry or report a conflict.
		_ = destination.Remove(staging)
		return fmt.Errorf("atomically publish Delivery update: %w", err)
	}
	return nil
}

func digest(data []byte) string {
	hash := sha256.Sum256(data)
	return fmt.Sprintf("sha256:%x", hash[:])
}
