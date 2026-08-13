package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"reasonix/internal/aip/contract"
)

func TestApplyAndRollbackDeliveryChecksSnapshots(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "app.txt"), []byte("good\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch, _, err := workspace.CanonicalDiff()
	if err != nil {
		t.Fatal(err)
	}
	commands := []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}
	receipt, err := ApplyDelivery(context.Background(), source, workspace.SourceSnapshot, patch, commands, filepath.Join(t.TempDir(), "backup"))
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Version != contract.Version {
		t.Fatalf("receipt version = %q, want %q", receipt.Version, contract.Version)
	}
	data, _ := os.ReadFile(filepath.Join(source, "app.txt"))
	if strings.ReplaceAll(string(data), "\r\n", "\n") != "good\n" || receipt.AfterSnapshotSHA256 == "" {
		t.Fatalf("delivery failed: %q %+v", data, receipt)
	}
	if err := RollbackDelivery(source, receipt); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(source, "app.txt"))
	if strings.ReplaceAll(string(data), "\r\n", "\n") != "bad\n" {
		t.Fatalf("rollback content = %q", data)
	}
}

func TestDeliveryPatchRecountsHunkHeaderWithoutChangingContent(t *testing.T) {
	source := makeSourceRepo(t)
	patch := []byte("--- a/app.txt\n+++ b/app.txt\n@@ -1,1 +1,9 @@\n-bad\n+good")
	if err := applyPatchAt(source, patch); err != nil {
		t.Fatalf("delivery rejected a mechanically recountable patch: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(source, "app.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "good" {
		t.Fatalf("delivery recount changed patch meaning: data=%q err=%v", data, err)
	}
}

func TestApplyDeliveryRefusesConcurrentSourceChange(t *testing.T) {
	source := makeSourceRepo(t)
	workspace, err := PrepareIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "app.txt"), []byte("good\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patch, _, err := workspace.CanonicalDiff()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "app.txt"), []byte("user change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyDelivery(context.Background(), source, workspace.SourceSnapshot, patch, []CommandSpec{{ID: "test", Command: testCommand()}}, filepath.Join(t.TempDir(), "backup")); err == nil {
		t.Fatal("concurrent source change was overwritten")
	}
	data, _ := os.ReadFile(filepath.Join(source, "app.txt"))
	if string(data) != "user change\n" {
		t.Fatal("source change was modified despite refusal")
	}
}

func TestApplyDeliveryUsesFrozenRestrictedSnapshotDomain(t *testing.T) {
	source := makeSourceRepo(t)
	if err := os.WriteFile(filepath.Join(source, "unrelated-private.txt"), []byte("do not inspect\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expected, err := SnapshotProject(source, []string{"app.txt"})
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := PrepareRestrictedIsolatedWorkspace(source, filepath.Join(t.TempDir(), "isolated"), []string{"app.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "app.txt"), []byte("good\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workspace.Root, "experiments"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace.Root, "experiments", "result.txt"), []byte("verified\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch, _, err := workspace.CanonicalDiff()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyDelivery(context.Background(), source, expected, patch, []CommandSpec{{ID: "test", Command: testCommand(), Timeout: 30 * time.Second}}, filepath.Join(t.TempDir(), "backup"))
	if err != nil {
		t.Fatalf("restricted delivery enumerated files outside its frozen snapshot: %v", err)
	}
	if len(receipt.BaselinePaths) != 1 || receipt.BaselinePaths[0] != "app.txt" {
		t.Fatalf("delivery receipt lost its restricted snapshot domain: %+v", receipt.BaselinePaths)
	}
	private, err := os.ReadFile(filepath.Join(source, "unrelated-private.txt"))
	if err != nil || string(private) != "do not inspect\n" {
		t.Fatalf("restricted delivery changed unrelated file: %q err=%v", private, err)
	}
	if err := RollbackDelivery(source, receipt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(source, "experiments", "result.txt")); !os.IsNotExist(err) {
		t.Fatalf("rollback retained restricted delivery output: %v", err)
	}
}
