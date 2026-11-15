package work

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// InputSpec is supplied by the AIP product entry. It identifies a user input;
// it does not grant the Worker permission to read or disclose that input.
type InputSpec struct {
	Path        string
	DisplayName string
	MediaType   string
}

// InputArtifact is the stable file identity bound into a Task Contract.
// Authority remains a separate decision.
type InputArtifact struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	DisplayName string `json:"display_name"`
	MediaType   string `json:"media_type,omitempty"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
}

func RegisterInputs(specs []InputSpec, authorize ...func(string) error) ([]InputArtifact, error) {
	inputs := make([]InputArtifact, 0, len(specs))
	seen := make(map[string]struct{}, len(specs))
	for index, spec := range specs {
		path, size, digest, err := inspectInput(strings.TrimSpace(spec.Path), authorize...)
		if err != nil {
			return nil, fmt.Errorf("input %d: %w", index+1, err)
		}
		if _, exists := seen[path]; exists {
			return nil, fmt.Errorf("input %d duplicates %s", index+1, path)
		}
		seen[path] = struct{}{}
		displayName := strings.TrimSpace(spec.DisplayName)
		if displayName == "" {
			displayName = filepath.Base(path)
		}
		inputs = append(inputs, InputArtifact{
			ID: fmt.Sprintf("input-%04d", index+1), Path: path,
			DisplayName: displayName, MediaType: strings.TrimSpace(spec.MediaType),
			Size: size, SHA256: digest,
		})
	}
	if err := ValidateInputArtifacts(inputs); err != nil {
		return nil, err
	}
	return inputs, nil
}

func ValidateInputsCurrent(inputs []InputArtifact) error {
	if err := ValidateInputArtifacts(inputs); err != nil {
		return err
	}
	for _, input := range inputs {
		path, size, digest, err := inspectInput(input.Path)
		if err != nil {
			return fmt.Errorf("validate %s: %w", input.ID, err)
		}
		if path != input.Path || size != input.Size || digest != input.SHA256 {
			return fmt.Errorf("task input %s changed after registration", input.ID)
		}
	}
	return nil
}

func inspectInput(path string, authorize ...func(string) error) (resolved string, size int64, digest string, err error) {
	if path == "" {
		return "", 0, "", fmt.Errorf("path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", 0, "", err
	}
	leaf, err := os.Lstat(abs)
	if err != nil {
		return "", 0, "", err
	}
	if leaf.Mode()&os.ModeSymlink != 0 {
		return "", 0, "", fmt.Errorf("leaf symlink is not a stable task input")
	}
	resolved, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", 0, "", err
	}
	file, err := os.Open(resolved)
	if err != nil {
		return "", 0, "", err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return "", 0, "", err
	}
	if !before.Mode().IsRegular() {
		return "", 0, "", fmt.Errorf("task input must be a regular file")
	}
	// Keep the handle across authorization. On Windows, path-based FileInfo
	// loads its identity lazily, so it cannot alone snapshot an authorized file.
	if !os.SameFile(leaf, before) {
		return "", 0, "", fmt.Errorf("task input changed before reading")
	}
	for _, check := range authorize {
		if err := check(resolved); err != nil {
			return "", 0, "", err
		}
	}
	current, err := os.Stat(resolved)
	if err != nil {
		return "", 0, "", err
	}
	if !os.SameFile(before, current) {
		return "", 0, "", fmt.Errorf("task input changed before reading")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", 0, "", err
	}
	after, err := file.Stat()
	if err != nil {
		return "", 0, "", err
	}
	if !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", 0, "", fmt.Errorf("task input changed while registering")
	}
	return filepath.Clean(resolved), after.Size(), "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

// ValidateInputArtifacts checks persisted identities without reopening files.
func ValidateInputArtifacts(inputs []InputArtifact) error {
	seen := make(map[string]struct{}, len(inputs))
	for index, input := range inputs {
		if input.ID != fmt.Sprintf("input-%04d", index+1) || !filepath.IsAbs(input.Path) ||
			filepath.Clean(input.Path) != input.Path || strings.TrimSpace(input.DisplayName) == "" ||
			input.Size < 0 || !validDigest(input.SHA256) {
			return fmt.Errorf("invalid task input %d", index+1)
		}
		if _, exists := seen[input.Path]; exists {
			return fmt.Errorf("duplicate task input path %s", input.Path)
		}
		seen[input.Path] = struct{}{}
	}
	return nil
}

func cloneInputs(inputs []InputArtifact) []InputArtifact {
	return append([]InputArtifact(nil), inputs...)
}
