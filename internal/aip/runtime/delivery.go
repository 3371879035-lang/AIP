package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"reasonix/internal/aip/contract"
)

type DeliveryFile struct {
	Path          string `json:"path"`
	ExistedBefore bool   `json:"existed_before"`
	BeforeSHA256  string `json:"before_sha256"`
	AfterSHA256   string `json:"after_sha256"`
}

type DeliveryReceipt struct {
	Version              string          `json:"version"`
	SourceRoot           string          `json:"source_root"`
	PatchSHA256          string          `json:"patch_sha256"`
	BeforeSnapshotSHA256 string          `json:"before_snapshot_sha256"`
	AfterSnapshotSHA256  string          `json:"after_snapshot_sha256"`
	BaselinePaths        []string        `json:"baseline_paths"`
	Files                []DeliveryFile  `json:"files"`
	Verification         []CommandResult `json:"verification"`
	AppliedAt            string          `json:"applied_at"`
	BackupDir            string          `json:"backup_dir"`
}

func ApplyDelivery(ctx context.Context, sourceRoot string, expected ProjectSnapshot, patch []byte, commands []CommandSpec, backupDir string) (DeliveryReceipt, error) {
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	baselinePaths := snapshotPaths(expected)
	current, err := SnapshotProject(root, baselinePaths)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	if current.SHA256 != expected.SHA256 {
		return DeliveryReceipt{}, errors.New("source project changed after AIP snapshot; delivery remains isolated")
	}
	touched, err := patchPaths(patch)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	if len(touched) == 0 {
		return DeliveryReceipt{}, errors.New("delivery patch touches no files")
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return DeliveryReceipt{}, err
	}
	receipt := DeliveryReceipt{
		Version: contract.Version, SourceRoot: root, BeforeSnapshotSHA256: expected.SHA256,
		BaselinePaths: baselinePaths, AppliedAt: time.Now().UTC().Format(time.RFC3339Nano), BackupDir: backupDir,
	}
	patchSum := sha256.Sum256(patch)
	receipt.PatchSHA256 = hex.EncodeToString(patchSum[:])
	for _, rel := range touched {
		full, err := resolveInside(root, rel)
		if err != nil {
			return DeliveryReceipt{}, err
		}
		entry := DeliveryFile{Path: rel}
		if data, readErr := os.ReadFile(full); readErr == nil {
			entry.ExistedBefore = true
			sum := sha256.Sum256(data)
			entry.BeforeSHA256 = hex.EncodeToString(sum[:])
			backup, err := resolveInside(backupDir, rel)
			if err != nil {
				return DeliveryReceipt{}, err
			}
			if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
				return DeliveryReceipt{}, err
			}
			if err := os.WriteFile(backup, data, 0o600); err != nil {
				return DeliveryReceipt{}, err
			}
		} else if !os.IsNotExist(readErr) {
			return DeliveryReceipt{}, readErr
		}
		receipt.Files = append(receipt.Files, entry)
	}
	// Close the hash-to-apply race for touched files after backups are durable.
	for _, file := range receipt.Files {
		full, _ := resolveInside(root, file.Path)
		if file.ExistedBefore {
			data, err := os.ReadFile(full)
			if err != nil {
				return DeliveryReceipt{}, errors.New("source file changed during delivery preparation")
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != file.BeforeSHA256 {
				return DeliveryReceipt{}, errors.New("source file changed during delivery preparation")
			}
		} else if _, err := os.Stat(full); !os.IsNotExist(err) {
			return DeliveryReceipt{}, errors.New("new delivery path appeared before patch application")
		}
	}
	if err := applyPatchAt(root, patch); err != nil {
		return DeliveryReceipt{}, err
	}
	verification, verifyErr := RunCommands(ctx, root, commands)
	if verifyErr != nil || !allCommandsPass(verification) {
		restoreErr := restoreDeliveryFiles(root, backupDir, receipt.Files)
		if verifyErr != nil {
			return DeliveryReceipt{}, fmt.Errorf("post-apply verification error: %w; restore: %v", verifyErr, restoreErr)
		}
		return DeliveryReceipt{}, fmt.Errorf("post-apply verification failed; source restored: %v", restoreErr)
	}
	receipt.Verification = verification
	for i := range receipt.Files {
		full, _ := resolveInside(root, receipt.Files[i].Path)
		data, err := os.ReadFile(full)
		if err != nil {
			_ = restoreDeliveryFiles(root, backupDir, receipt.Files)
			return DeliveryReceipt{}, fmt.Errorf("read delivered file: %w", err)
		}
		sum := sha256.Sum256(data)
		receipt.Files[i].AfterSHA256 = hex.EncodeToString(sum[:])
	}
	after, err := SnapshotProject(root, deliverySnapshotPaths(receipt))
	if err != nil {
		_ = restoreDeliveryFiles(root, backupDir, receipt.Files)
		return DeliveryReceipt{}, err
	}
	receipt.AfterSnapshotSHA256 = after.SHA256
	return receipt, nil
}

func RollbackDelivery(sourceRoot string, receipt DeliveryReceipt) error {
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		return err
	}
	current, err := SnapshotProject(root, receiptSnapshotPaths(receipt, true))
	if err != nil {
		return err
	}
	if current.SHA256 != receipt.AfterSnapshotSHA256 {
		return errors.New("source changed after delivery; automatic rollback refused")
	}
	if err := restoreDeliveryFiles(root, receipt.BackupDir, receipt.Files); err != nil {
		return err
	}
	restored, err := SnapshotProject(root, receiptSnapshotPaths(receipt, false))
	if err != nil {
		return err
	}
	if restored.SHA256 != receipt.BeforeSnapshotSHA256 {
		return errors.New("rollback completed file restoration but snapshot hash does not match baseline")
	}
	return nil
}

func snapshotPaths(snapshot ProjectSnapshot) []string {
	paths := make([]string, 0, len(snapshot.Files))
	for _, file := range snapshot.Files {
		paths = append(paths, file.Path)
	}
	return uniqueSorted(paths)
}

func deliverySnapshotPaths(receipt DeliveryReceipt) []string {
	paths := append([]string(nil), receipt.BaselinePaths...)
	for _, file := range receipt.Files {
		paths = append(paths, file.Path)
	}
	return uniqueSorted(paths)
}

func receiptSnapshotPaths(receipt DeliveryReceipt, includeDeliveryFiles bool) []string {
	// Receipts created before restricted delivery recorded its snapshot domain
	// used whole-project snapshots. Preserve that rollback behavior when the
	// new field is absent.
	if receipt.BaselinePaths == nil {
		return nil
	}
	if includeDeliveryFiles {
		return deliverySnapshotPaths(receipt)
	}
	return append([]string(nil), receipt.BaselinePaths...)
}

func patchPaths(patch []byte) ([]string, error) {
	var paths []string
	for _, line := range strings.Split(strings.ReplaceAll(string(patch), "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "+++ ") {
			continue
		}
		path := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
		if path == "/dev/null" {
			return nil, errors.New("delete patches are not deliverable")
		}
		path = strings.TrimPrefix(path, "b/")
		path = strings.Split(path, "\t")[0]
		clean, err := normalizeDeliveryPath(path)
		if err != nil {
			return nil, err
		}
		paths = append(paths, clean)
	}
	paths = uniqueSorted(paths)
	return paths, nil
}

func normalizeDeliveryPath(path string) (string, error) {
	path = filepath.Clean(filepath.FromSlash(strings.TrimSpace(path)))
	if path == "" || path == "." || filepath.IsAbs(path) || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid delivery path %q", path)
	}
	return filepath.ToSlash(path), nil
}

func applyPatchAt(root string, patch []byte) error {
	patch = normalizeGitPatch(patch)
	check := exec.Command("git", "apply", "--check", "--recount", "--whitespace=nowarn", "-")
	check.Dir = root
	check.Stdin = bytes.NewReader(patch)
	if output, err := check.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply --check: %w: %s", err, strings.TrimSpace(string(output)))
	}
	apply := exec.Command("git", "apply", "--recount", "--whitespace=nowarn", "-")
	apply.Dir = root
	apply.Stdin = bytes.NewReader(patch)
	if output, err := apply.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func restoreDeliveryFiles(root, backupDir string, files []DeliveryFile) error {
	for _, file := range files {
		full, err := resolveInside(root, file.Path)
		if err != nil {
			return err
		}
		if !file.ExistedBefore {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		backup, err := resolveInside(backupDir, file.Path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(backup)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func allCommandsPass(results []CommandResult) bool {
	if len(results) == 0 {
		return false
	}
	for _, result := range results {
		if result.TimedOut || result.ExitCode != 0 {
			return false
		}
	}
	return true
}

func uniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
