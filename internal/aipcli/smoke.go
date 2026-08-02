package aipcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	aipruntime "reasonix/internal/aip/runtime"
	"reasonix/internal/aip/scope"
	"reasonix/internal/aip/smokefixture"
)

func smokeVerificationCommands() []aipruntime.CommandSpec {
	return []aipruntime.CommandSpec{{
		ID: "python-unittest", Command: "python -B -m unittest discover -v",
		Timeout: 2 * time.Minute, EnforceSandbox: true,
	}}
}

func applySmokeVerificationCommands(discovery *aipruntime.Discovery) {
	commands := smokeVerificationCommands()
	trusted := make([]scope.TrustedCommand, 0, len(commands))
	ids := make([]string, 0, len(commands))
	for _, command := range commands {
		trusted = append(trusted, scope.TrustedCommand{ID: command.ID, Command: command.Command})
		ids = append(ids, command.ID)
	}
	discovery.Commands = commands
	discovery.Trusted.Commands = trusted
	discovery.Candidate.CommandIDs = ids
}

func prepareSmokeSource(home, caseID string) (string, string, error) {
	definition, err := smokefixture.Definition(caseID)
	if err != nil {
		return "", "", err
	}
	base := filepath.Join(home, "smoke-sources")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", "", err
	}
	root, err := os.MkdirTemp(base, caseID+"-")
	if err != nil {
		return "", "", err
	}
	if _, err := smokefixture.Write(root, caseID); err != nil {
		return "", "", err
	}
	return root, definition.Request, nil
}

type smokeMockWorker struct{ caseID string }

func (w smokeMockWorker) Execute(_ context.Context, request aipruntime.WorkerRequest) (aipruntime.WorkerResult, error) {
	definition, err := smokefixture.Definition(w.caseID)
	if err != nil {
		return aipruntime.WorkerResult{}, fmt.Errorf("mock worker supports smoke cases only: %w", err)
	}
	if err := os.WriteFile(
		filepath.Join(request.WorkspaceRoot, definition.ImplementationPath),
		[]byte(definition.CorrectedSource),
		0o644,
	); err != nil {
		return aipruntime.WorkerResult{}, err
	}
	return aipruntime.WorkerResult{
		SessionID: "mock-worker-" + w.caseID, CallID: fmt.Sprintf("mock-%s-%d", w.caseID, request.Attempt),
		Transcript: fmt.Sprintf("{\"role\":\"mock-worker\",\"case\":%q,\"attempt\":%d}\n", w.caseID, request.Attempt),
	}, nil
}

func smokeLanguage(caseID string) string {
	if strings.TrimSpace(caseID) == "" {
		return "unknown"
	}
	return "python"
}

func smokeTaskType(caseID string) string {
	switch caseID {
	case "004":
		return "small-code-change"
	case "005":
		return "bug-fix-with-test"
	case "006":
		return "refactor-boundary"
	default:
		return "code-change"
	}
}
