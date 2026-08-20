package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"reasonix/internal/aip/graph"
	"reasonix/internal/shellparse"
)

// validateCommandSpec prevents a model from smuggling a second container
// runtime through a shell string. Container execution is possible only through
// the typed Host contract below.
func validateCommandSpec(spec CommandSpec) error {
	if strings.TrimSpace(spec.ID) == "" {
		return errors.New("runtime command requires id")
	}
	if spec.RuntimeEnvironment != nil {
		if strings.TrimSpace(spec.Command) != "" {
			return errors.New("runtime environment command must use container args, not a shell command")
		}
		if len(spec.ContainerArgs) == 0 {
			return errors.New("runtime environment command requires a container argv")
		}
		if err := spec.RuntimeEnvironment.Validate(); err != nil {
			return fmt.Errorf("runtime environment contract: %w", err)
		}
		for _, argument := range spec.ContainerArgs {
			if strings.TrimSpace(argument) == "" || strings.ContainsAny(argument, "\r\n") {
				return errors.New("runtime environment command contains an invalid argv")
			}
		}
		return nil
	}
	if len(spec.ContainerArgs) > 0 {
		return errors.New("container argv requires a runtime environment contract")
	}
	if strings.TrimSpace(spec.Command) == "" {
		return errors.New("runtime command requires a command")
	}
	if isRawDockerCommand(spec.Command) {
		return errors.New("raw docker command is forbidden; use a Host runtime environment contract")
	}
	return nil
}

func commandDisplay(spec CommandSpec) string {
	if spec.RuntimeEnvironment == nil {
		return spec.Command
	}
	return "host-managed-container:" + spec.RuntimeEnvironment.ID + " " + strings.Join(spec.ContainerArgs, " ")
}

func isRawDockerCommand(command string) bool {
	static, err := shellparse.ParseStaticCommand(command, shellparse.StaticCommandPolicy{})
	if err == nil && len(static.Argv) > 0 {
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(static.Argv[0])), ".exe")
		if base == "docker" || base == "docker-compose" {
			return true
		}
	}
	lower := strings.ToLower(strings.TrimSpace(command))
	return strings.HasPrefix(lower, "docker ") || strings.HasPrefix(lower, "docker.exe ") || strings.HasPrefix(lower, "docker-compose ")
}

func runContainerCommand(ctx context.Context, root string, spec CommandSpec) (CommandResult, error) {
	if err := validateCommandSpec(spec); err != nil {
		return CommandResult{}, err
	}
	contract := spec.RuntimeEnvironment.Normalize()
	receipt, err := contract.Receipt()
	if err != nil {
		return CommandResult{}, err
	}
	result := CommandResult{
		ID: spec.ID, Command: commandDisplay(spec), Executable: "docker", RuntimeEnvironment: &receipt,
	}
	if err := preflightRuntimeEnvironment(contract, root); err != nil {
		result.ExitCode = -1
		result.Stderr = "runtime-environment-unavailable: " + err.Error()
		return result, nil
	}
	runArgs, err := contract.DockerRunArgs(spec.ContainerArgs)
	if err != nil {
		return CommandResult{}, err
	}
	if len(runArgs) < 4 {
		return CommandResult{}, errors.New("runtime environment generated an invalid Docker argv")
	}

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	containerName := runtimeContainerName(root, spec.ID)
	created := false
	defer func() {
		if !created {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		_, _, _, _, _ = runProcess(cleanupCtx, []string{"docker", "rm", "-f", containerName})
	}()

	start := time.Now()
	createArgs := append([]string{"docker", "create", "--name", containerName}, runArgs[3:]...)
	_, createStderr, createExit, createTimedOut, createErr := runProcess(commandCtx, createArgs)
	if createErr != nil {
		return containerProcessFailure(result, start, createErr)
	}
	if createTimedOut {
		result.ExitCode, result.TimedOut, result.Stderr, result.DurationMS = -1, true, createStderr, time.Since(start).Milliseconds()
		return result, nil
	}
	if createExit != 0 {
		result.ExitCode, result.Stderr, result.DurationMS = createExit, createStderr, time.Since(start).Milliseconds()
		return result, nil
	}
	created = true

	inspectStdout, inspectStderr, inspectExit, inspectTimedOut, inspectErr := runProcess(commandCtx, []string{"docker", "inspect", "--format", "{{json .Mounts}}", containerName})
	if inspectErr != nil {
		return containerProcessFailure(result, start, inspectErr)
	}
	if inspectTimedOut {
		result.ExitCode, result.TimedOut, result.Stderr, result.DurationMS = -1, true, inspectStderr, time.Since(start).Milliseconds()
		return result, nil
	}
	if inspectExit != 0 {
		result.ExitCode, result.Stderr, result.DurationMS = inspectExit, inspectStderr, time.Since(start).Milliseconds()
		return result, nil
	}
	observed, err := parseDockerMounts(inspectStdout)
	if err != nil {
		result.ExitCode, result.Stderr, result.DurationMS = -1, "runtime-environment-unavailable: invalid docker inspect mounts: "+err.Error(), time.Since(start).Milliseconds()
		return result, nil
	}
	if err := contract.ValidateObservedMounts(observed); err != nil {
		result.ExitCode, result.Stderr, result.DurationMS = -1, "runtime-environment-unavailable: docker mount mismatch: "+err.Error(), time.Since(start).Milliseconds()
		return result, nil
	}
	result.RuntimeEnvironment.ObservedMounts = observed
	result.RuntimeEnvironment.InspectVerified = true

	stdout, stderr, exitCode, timedOut, startErr := runProcess(commandCtx, []string{"docker", "start", "-a", containerName})
	if startErr != nil {
		return containerProcessFailure(result, start, startErr)
	}
	result.Stdout, result.Stderr, result.ExitCode, result.TimedOut, result.DurationMS = stdout, stderr, exitCode, timedOut, time.Since(start).Milliseconds()
	return result, nil
}

func preflightRuntimeEnvironment(contract graph.RuntimeEnvironmentContract, workspaceRoot string) error {
	if !sameRuntimeHostPath(contract.HostRoot, workspaceRoot) {
		return fmt.Errorf("workspace root %q does not match contract host root %q", workspaceRoot, contract.HostRoot)
	}
	for _, mount := range contract.Mounts {
		info, err := os.Stat(mount.HostPath)
		if err != nil {
			return fmt.Errorf("mount source %q is unavailable: %w", mount.HostPath, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("mount source %q is not a directory", mount.HostPath)
		}
	}
	for _, containerPath := range contract.ExpectedContainerPaths {
		hostPath, err := contract.HostPathForContainer(containerPath)
		if err != nil {
			return err
		}
		if _, err := os.Stat(hostPath); err != nil {
			return fmt.Errorf("expected container path %q maps to unavailable host path %q: %w", containerPath, hostPath, err)
		}
	}
	return nil
}

func sameRuntimeHostPath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(strings.TrimSpace(left)), filepath.Clean(strings.TrimSpace(right)))
}

func runtimeContainerName(root, id string) string {
	sum := sha256.Sum256([]byte(root + "\x00" + id + "\x00" + fmt.Sprint(time.Now().UnixNano())))
	return "aip-" + hex.EncodeToString(sum[:])[:20]
}

func containerProcessFailure(result CommandResult, start time.Time, err error) (CommandResult, error) {
	result.ExitCode = -1
	result.Stderr = "runtime-environment-unavailable: " + err.Error()
	result.DurationMS = time.Since(start).Milliseconds()
	return result, nil
}

func runProcess(ctx context.Context, argv []string) (stdout, stderr string, exitCode int, timedOut bool, err error) {
	if len(argv) == 0 {
		return "", "", -1, false, errors.New("empty process argv")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append([]string(nil), os.Environ()...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	stdout, stderr = out.String(), errOut.String()
	if ctx.Err() == context.DeadlineExceeded {
		return stdout, stderr, -1, true, nil
	}
	if err == nil {
		return stdout, stderr, 0, false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return stdout, stderr, exitErr.ExitCode(), false, nil
	}
	return stdout, stderr, -1, false, err
}

func parseDockerMounts(raw string) ([]graph.RuntimeMount, error) {
	var values []struct {
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &values); err != nil {
		return nil, err
	}
	result := make([]graph.RuntimeMount, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value.Source) == "" || strings.TrimSpace(value.Destination) == "" {
			return nil, errors.New("docker inspect mount is missing source or destination")
		}
		result = append(result, graph.RuntimeMount{HostPath: value.Source, ContainerPath: value.Destination, ReadOnly: !value.RW})
	}
	return result, nil
}
