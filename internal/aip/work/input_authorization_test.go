package work

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInputRegistrationBindsAuthorizedFileBeforeReading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(path, []byte("authorized"), 0600); err != nil {
		t.Fatal(err)
	}
	register, ok := any(RegisterInputs).(func([]InputSpec, ...func(string) error) ([]InputArtifact, error))
	if !ok {
		t.Fatal("registration cannot bind authorization to its resolved file")
	}
	called := false
	var replacementErr error
	inputs, err := register([]InputSpec{{Path: path}}, func(resolved string) error {
		called = true
		if resolved != path {
			t.Fatalf("authorized wrong path %s", resolved)
		}
		if err := os.Rename(path, path+".old"); err != nil {
			replacementErr = err
			return err
		}
		return os.WriteFile(path, []byte("must-not-read"), 0600)
	})
	// Windows may deny replacement while the registered handle is open.
	if !called || err == nil || len(inputs) != 0 || (!strings.Contains(err.Error(), "changed") && (replacementErr == nil || !errors.Is(err, replacementErr))) {
		t.Fatalf("replacement read after authorization: %+v %v", inputs, err)
	}
}
