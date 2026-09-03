// Package execution defines the narrow seam between AIP product governance
// and a low-level execution runtime. Runtime implementations perform work and
// report facts; they do not own Run, Verification, Delivery, or user meaning.
package execution

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

type Runtime interface {
	Execute(context.Context, Request) (Result, error)
}

type Request struct {
	RunID     string
	AttemptID string
	Workspace string
	Contract  work.TaskContractRevision
	Authority authority.Grant
}

type Result struct {
	Facts         []Fact
	CandidateRoot string
	WorkerMessage string
}

func ValidateRequest(request Request) error {
	if strings.TrimSpace(request.RunID) == "" || strings.TrimSpace(request.AttemptID) == "" {
		return fmt.Errorf("Run and Attempt ids are required")
	}
	if request.Contract.RunID() != request.RunID || request.Authority.RunID() != request.RunID {
		return fmt.Errorf("execution inputs do not belong to one Run")
	}
	abs, err := filepath.Abs(request.Workspace)
	if err != nil {
		return fmt.Errorf("resolve execution workspace: %w", err)
	}
	if !request.Authority.AllowsWritePath(abs) {
		return fmt.Errorf("execution workspace is outside current Authority")
	}
	return nil
}

func ValidateResult(request Request, result Result) error {
	if err := ValidateRequest(request); err != nil {
		return err
	}
	workspace, err := filepath.Abs(request.Workspace)
	if err != nil {
		return fmt.Errorf("resolve execution workspace: %w", err)
	}
	if strings.TrimSpace(result.CandidateRoot) != "" {
		candidate, err := filepath.Abs(result.CandidateRoot)
		if err != nil {
			return fmt.Errorf("resolve candidate root: %w", err)
		}
		if !samePath(candidate, workspace) {
			return fmt.Errorf("Runtime returned a candidate outside its execution workspace")
		}
	}
	workerMessageFacts := 0
	for index, fact := range result.Facts {
		if err := fact.Validate(); err != nil {
			return fmt.Errorf("Fact %d: %w", index, err)
		}
		if fact.FileChange != nil && !request.Authority.AllowsWritePath(fact.FileChange.Path) {
			return fmt.Errorf("Fact %d reports a file change outside current Authority", index)
		}
		if fact.CapabilityRequest != nil &&
			(fact.CapabilityRequest.GrantID != request.Authority.ID() ||
				fact.CapabilityRequest.RunID != request.RunID ||
				fact.CapabilityRequest.RunLineageID != request.Authority.RunLineageID()) {
			return fmt.Errorf("Fact %d capability request does not belong to current Authority", index)
		}
		if fact.WorkerOutput != nil {
			workerMessageFacts++
			if fact.WorkerOutput.Text != result.WorkerMessage {
				return fmt.Errorf("Fact %d worker message does not match Result", index)
			}
		}
	}
	if strings.TrimSpace(result.WorkerMessage) != "" && workerMessageFacts != 1 {
		return fmt.Errorf("WorkerMessage requires exactly one matching Fact")
	}
	return nil
}

func samePath(left, right string) bool {
	leftRel, err := filepath.Rel(left, right)
	return err == nil && leftRel == "."
}
