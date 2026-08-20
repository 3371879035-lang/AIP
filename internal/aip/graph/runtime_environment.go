package graph

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const RuntimeEnvironmentContractVersion = "aip.runtime-environment/v1"

// RuntimeMount is a Host-declared bind mount. The model never supplies raw
// Docker flags; it can only receive a bounded task contract whose mapping is
// validated and rendered by the Host.
type RuntimeMount struct {
	HostPath      string `json:"host_path"`
	ContainerPath string `json:"container_path"`
	ReadOnly      bool   `json:"read_only"`
}

// RuntimeEnvironmentContract is the single source of truth for host/container
// mapping. It eliminates the two independent path strings that previously
// appeared in prompts and model-authored commands.
type RuntimeEnvironmentContract struct {
	Version                string            `json:"version"`
	ID                     string            `json:"id"`
	HostRoot               string            `json:"host_root"`
	ContainerRoot          string            `json:"container_root"`
	Image                  string            `json:"image"`
	ImageDigest            string            `json:"image_digest,omitempty"`
	Mounts                 []RuntimeMount    `json:"mounts"`
	WorkingDirectory       string            `json:"working_directory"`
	Entrypoint             string            `json:"entrypoint,omitempty"`
	Interpreter            string            `json:"interpreter"`
	Environment            map[string]string `json:"environment,omitempty"`
	ExpectedContainerPaths []string          `json:"expected_container_paths,omitempty"`
}

// RuntimeEnvironmentReceipt is an immutable rendering of the contract that
// can be stored beside Harness evidence without exposing command transcripts.
type RuntimeEnvironmentReceipt struct {
	ContractID             string         `json:"contract_id"`
	ContractHash           string         `json:"contract_hash"`
	ImageReference         string         `json:"image_reference"`
	WorkingDirectory       string         `json:"working_directory"`
	Mounts                 []RuntimeMount `json:"mounts"`
	ExpectedContainerPaths []string       `json:"expected_container_paths"`
	ObservedMounts         []RuntimeMount `json:"observed_mounts,omitempty"`
	InspectVerified        bool           `json:"inspect_verified"`
	HostGenerated          bool           `json:"host_generated"`
}

// PublicRuntimeMount is the container-facing part of a Host-owned mount. Host
// paths are deliberately excluded because a recovery role needs to diagnose
// mapping drift without learning workstation-specific locations.
type PublicRuntimeMount struct {
	ContainerPath string `json:"container_path"`
	ReadOnly      bool   `json:"read_only"`
}

// PublicRuntimeEnvironmentEvidence is the safe runtime projection that may
// leave the Harness boundary. Environment values, host roots, entrypoints, and
// command argv remain private to the Host.
type PublicRuntimeEnvironmentEvidence struct {
	ContractHash           string               `json:"contract_hash"`
	ImageReference         string               `json:"image_reference"`
	WorkingDirectory       string               `json:"working_directory"`
	Mounts                 []PublicRuntimeMount `json:"mounts,omitempty"`
	ExpectedContainerPaths []string             `json:"expected_container_paths,omitempty"`
	ObservedMounts         []PublicRuntimeMount `json:"observed_mounts,omitempty"`
	InspectVerified        bool                 `json:"inspect_verified"`
	HostGenerated          bool                 `json:"host_generated"`
}

// PublicRuntimeEnvironmentProjection strips Host-only mount sources from an
// immutable receipt before it enters L1/L2 recovery evidence.
func PublicRuntimeEnvironmentProjection(receipt *RuntimeEnvironmentReceipt) *PublicRuntimeEnvironmentEvidence {
	if receipt == nil {
		return nil
	}
	project := func(mounts []RuntimeMount) []PublicRuntimeMount {
		result := make([]PublicRuntimeMount, 0, len(mounts))
		for _, mount := range mounts {
			result = append(result, PublicRuntimeMount{ContainerPath: mount.ContainerPath, ReadOnly: mount.ReadOnly})
		}
		return result
	}
	return &PublicRuntimeEnvironmentEvidence{
		ContractHash:           receipt.ContractHash,
		ImageReference:         receipt.ImageReference,
		WorkingDirectory:       receipt.WorkingDirectory,
		Mounts:                 project(receipt.Mounts),
		ExpectedContainerPaths: append([]string(nil), receipt.ExpectedContainerPaths...),
		ObservedMounts:         project(receipt.ObservedMounts),
		InspectVerified:        receipt.InspectVerified,
		HostGenerated:          receipt.HostGenerated,
	}
}

func (c RuntimeEnvironmentContract) Normalize() RuntimeEnvironmentContract {
	c.Version = strings.TrimSpace(c.Version)
	c.ID = strings.TrimSpace(c.ID)
	c.HostRoot = filepath.Clean(strings.TrimSpace(c.HostRoot))
	c.ContainerRoot = normalizeContainerPath(c.ContainerRoot)
	c.Image = strings.TrimSpace(c.Image)
	c.ImageDigest = strings.TrimSpace(c.ImageDigest)
	c.WorkingDirectory = normalizeContainerPath(c.WorkingDirectory)
	c.Entrypoint = strings.TrimSpace(c.Entrypoint)
	c.Interpreter = strings.TrimSpace(c.Interpreter)
	c.Mounts = append([]RuntimeMount(nil), c.Mounts...)
	for index := range c.Mounts {
		c.Mounts[index].HostPath = filepath.Clean(strings.TrimSpace(c.Mounts[index].HostPath))
		c.Mounts[index].ContainerPath = normalizeContainerPath(c.Mounts[index].ContainerPath)
	}
	sort.Slice(c.Mounts, func(i, j int) bool {
		if c.Mounts[i].ContainerPath == c.Mounts[j].ContainerPath {
			return c.Mounts[i].HostPath < c.Mounts[j].HostPath
		}
		return c.Mounts[i].ContainerPath < c.Mounts[j].ContainerPath
	})
	c.ExpectedContainerPaths = normalizeContainerPaths(c.ExpectedContainerPaths)
	if len(c.Environment) > 0 {
		environment := make(map[string]string, len(c.Environment))
		for key, value := range c.Environment {
			environment[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
		c.Environment = environment
	}
	return c
}

func (c RuntimeEnvironmentContract) Validate() error {
	c = c.Normalize()
	if c.Version != RuntimeEnvironmentContractVersion {
		return fmt.Errorf("unknown runtime environment contract version %q", c.Version)
	}
	if c.ID == "" || c.HostRoot == "." || c.ContainerRoot == "." || c.Image == "" || c.Interpreter == "" {
		return errors.New("runtime environment requires id, roots, image and interpreter")
	}
	if !filepath.IsAbs(c.HostRoot) {
		return errors.New("runtime environment host root must be absolute")
	}
	if !isAbsoluteContainerPath(c.ContainerRoot) || !isAbsoluteContainerPath(c.WorkingDirectory) {
		return errors.New("runtime environment container root and working directory must be absolute")
	}
	if !containerPathWithin(c.ContainerRoot, c.WorkingDirectory) {
		return errors.New("runtime environment working directory must remain under container root")
	}
	if len(c.Mounts) == 0 {
		return errors.New("runtime environment requires at least one explicit bind mount")
	}
	seenHost, seenContainer := map[string]bool{}, map[string]bool{}
	rootMapped := false
	for _, mount := range c.Mounts {
		if mount.HostPath == "." || !filepath.IsAbs(mount.HostPath) || !isAbsoluteContainerPath(mount.ContainerPath) {
			return errors.New("runtime environment mount paths must be absolute")
		}
		hostKey := strings.ToLower(filepath.Clean(mount.HostPath))
		containerKey := mount.ContainerPath
		if seenHost[hostKey] || seenContainer[containerKey] {
			return errors.New("runtime environment mount mapping is duplicated")
		}
		seenHost[hostKey], seenContainer[containerKey] = true, true
		if sameHostPath(mount.HostPath, c.HostRoot) && mount.ContainerPath == c.ContainerRoot {
			rootMapped = true
		}
	}
	if !rootMapped {
		return errors.New("runtime environment host root must map directly to container root")
	}
	for _, expected := range c.ExpectedContainerPaths {
		if !isAbsoluteContainerPath(expected) || !containerPathCoveredByMount(c.Mounts, expected) {
			return fmt.Errorf("expected container path %q is outside declared mounts", expected)
		}
	}
	for key, value := range c.Environment {
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "=\r\n") || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid runtime environment variable %q", key)
		}
	}
	return nil
}

func (c RuntimeEnvironmentContract) ImageReference() string {
	c = c.Normalize()
	if c.ImageDigest == "" || strings.Contains(c.Image, "@") {
		return c.Image
	}
	return c.Image + "@" + c.ImageDigest
}

// DockerRunArgs produces the only permitted Docker invocation. Because it is
// an argv, no model-provided shell fragment can alter mount or environment
// boundaries.
func (c RuntimeEnvironmentContract) DockerRunArgs(commandArgs []string) ([]string, error) {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if len(commandArgs) == 0 {
		return nil, errors.New("runtime environment requires a command argv")
	}
	for _, argument := range commandArgs {
		if strings.TrimSpace(argument) == "" || strings.ContainsAny(argument, "\r\n") {
			return nil, errors.New("runtime environment command argv contains an invalid argument")
		}
	}
	args := []string{"docker", "run", "--rm"}
	for _, mount := range c.Mounts {
		spec := "type=bind,src=" + filepath.ToSlash(mount.HostPath) + ",dst=" + mount.ContainerPath
		if mount.ReadOnly {
			spec += ",readonly"
		}
		args = append(args, "--mount", spec)
	}
	keys := make([]string, 0, len(c.Environment))
	for key := range c.Environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--env", key+"="+c.Environment[key])
	}
	args = append(args, "--workdir", c.WorkingDirectory)
	if c.Entrypoint != "" {
		args = append(args, "--entrypoint", c.Entrypoint)
	}
	args = append(args, c.ImageReference(), c.Interpreter)
	args = append(args, commandArgs...)
	return args, nil
}

func (c RuntimeEnvironmentContract) Receipt() (RuntimeEnvironmentReceipt, error) {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return RuntimeEnvironmentReceipt{}, err
	}
	hash, err := HashJSON(c)
	if err != nil {
		return RuntimeEnvironmentReceipt{}, err
	}
	return RuntimeEnvironmentReceipt{
		ContractID: c.ID, ContractHash: hash, ImageReference: c.ImageReference(),
		WorkingDirectory: c.WorkingDirectory, Mounts: append([]RuntimeMount(nil), c.Mounts...),
		ExpectedContainerPaths: append([]string(nil), c.ExpectedContainerPaths...), HostGenerated: true,
	}, nil
}

// ContainerPathForHost is useful to Host preflight code and refuses paths that
// are not covered by an explicit mapping.
func (c RuntimeEnvironmentContract) ContainerPathForHost(hostPath string) (string, error) {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return "", err
	}
	hostPath = filepath.Clean(strings.TrimSpace(hostPath))
	for _, mount := range c.Mounts {
		rel, err := filepath.Rel(mount.HostPath, hostPath)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		return path.Join(mount.ContainerPath, filepath.ToSlash(rel)), nil
	}
	return "", fmt.Errorf("host path %q is outside runtime environment mounts", hostPath)
}

// HostPathForContainer is the inverse mapping used by Host preflight before a
// container starts. It makes a missing mounted entrypoint an environment fact,
// rather than a vague model failure.
func (c RuntimeEnvironmentContract) HostPathForContainer(containerPath string) (string, error) {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return "", err
	}
	containerPath = normalizeContainerPath(containerPath)
	for _, mount := range c.Mounts {
		if !containerPathWithin(mount.ContainerPath, containerPath) {
			continue
		}
		rel := strings.TrimPrefix(containerPath, mount.ContainerPath)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return mount.HostPath, nil
		}
		return filepath.Join(mount.HostPath, filepath.FromSlash(rel)), nil
	}
	return "", fmt.Errorf("container path %q is outside runtime environment mounts", containerPath)
}

// ValidateObservedMounts checks Docker inspect output against the Host-owned
// contract. It is intentionally exact: a container with an unexpected host
// source, target, or writable mode is not an AIP runtime environment.
func (c RuntimeEnvironmentContract) ValidateObservedMounts(observed []RuntimeMount) error {
	c = c.Normalize()
	if err := c.Validate(); err != nil {
		return err
	}
	if len(observed) != len(c.Mounts) {
		return fmt.Errorf("runtime environment mount count mismatch: observed=%d expected=%d", len(observed), len(c.Mounts))
	}
	for _, expected := range c.Mounts {
		matched := false
		for _, actual := range observed {
			if sameHostPath(expected.HostPath, actual.HostPath) && normalizeContainerPath(expected.ContainerPath) == normalizeContainerPath(actual.ContainerPath) && expected.ReadOnly == actual.ReadOnly {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("runtime environment mount missing or drifted: %s -> %s", expected.HostPath, expected.ContainerPath)
		}
	}
	return nil
}

func normalizeContainerPath(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\\", "/"))
	if value == "" {
		return ""
	}
	return path.Clean(value)
}

func normalizeContainerPaths(values []string) []string {
	seen := map[string]bool{}
	for _, value := range values {
		if value = normalizeContainerPath(value); value != "" {
			seen[value] = true
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func isAbsoluteContainerPath(value string) bool { return strings.HasPrefix(value, "/") }

func containerPathWithin(root, candidate string) bool {
	root, candidate = normalizeContainerPath(root), normalizeContainerPath(candidate)
	return candidate == root || strings.HasPrefix(candidate, root+"/")
}

func containerPathCoveredByMount(mounts []RuntimeMount, candidate string) bool {
	for _, mount := range mounts {
		if containerPathWithin(mount.ContainerPath, candidate) {
			return true
		}
	}
	return false
}

func sameHostPath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}
