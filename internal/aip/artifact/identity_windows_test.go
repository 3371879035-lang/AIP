//go:build windows

package artifact

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"reasonix/internal/aip/work"
)

func TestInspectorSelectedIdentityDoesNotMoveInputOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brief.txt")
	if err := os.WriteFile(path, []byte("PUBLIC-ARTIFACT-CONTROL"), 0600); err != nil {
		t.Fatal(err)
	}
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path}})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": path})
	for _, registered := range []bool{false, true} {
		ownerCalled := false
		inspector, err := NewInspector(nil, WithAccessToken(uintptr(windows.InvalidHandle)), WithAdditionalInputs(func() ([]work.InputArtifact, error) {
			// This is the trusted input registry. It remains usable even when
			// selection of the file I/O identity fails.
			ownerCalled = true
			if registered {
				return inputs, nil
			}
			return nil, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		out, images, err := inspector.ExecuteWithImages(context.Background(), args)
		if !ownerCalled || err == nil || strings.Contains(out, "PUBLIC-ARTIFACT-CONTROL") || len(images) != 0 {
			t.Fatalf("identity/registry boundary failed: registered=%v called=%v out=%q err=%v", registered, ownerCalled, out, err)
		}
	}
}
