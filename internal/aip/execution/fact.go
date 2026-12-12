package execution

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/secrets"
)

type FactKind string

const (
	FactToolAction        FactKind = "tool_action"
	FactToolResult        FactKind = "tool_result"
	FactFileChange        FactKind = "file_change"
	FactCapabilityRequest FactKind = "capability_request"
	FactProcessBoundary   FactKind = "process_boundary"
	FactWorkerMessage     FactKind = "worker_message"
	FactExecutionError    FactKind = "execution_error"
	FactRepairCheckpoint  FactKind = "repair_checkpoint"
)

type ToolAction struct {
	ToolName string `json:"tool_name"`
	Path     string `json:"path,omitempty"`
}

type ToolResult struct {
	ToolName string `json:"tool_name"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
	// False also covers historical records that did not retain truncation facts.
	Complete     bool `json:"complete,omitempty"`
	ExitObserved bool `json:"exit_observed,omitempty"`
}

type FileChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
}

// One atomic observation: changed files followed by a tool failure. It is not
// an Attempt or a finding that the changes caused the failure.
type RepairCheckpoint struct {
	Sequence int          `json:"sequence"`
	Changes  []FileChange `json:"changes"`
	Failure  ToolResult   `json:"failure"`
	// A process completed normally in between, not proof of a passing test.
	InterveningSuccess bool `json:"intervening_success,omitempty"`
}

type WorkerOutput struct {
	Text string `json:"text"`
}

// ProcessBoundary records the host-enforced facts for one local process. It is
// evidence only; it cannot grant Authority or decide a product outcome.
type ProcessBoundary struct {
	Command          string   `json:"command"`
	WorkingDirectory string   `json:"working_directory"`
	Enforcement      string   `json:"enforcement"`
	WriteRoots       []string `json:"write_roots,omitempty"`
	Network          string   `json:"network"`
}

type ExecutionFailure struct {
	Message string `json:"message"`
	// Origin records a runtime failure, not a verdict on the implementation.
	// Empty preserves the meaning of existing execution failure records.
	Origin string `json:"origin,omitempty"`
	// BeforeWork means no work was observed before the interruption.
	BeforeWork bool `json:"before_work,omitempty"`
}

const FailureOriginRuntime = "runtime"

type Fact struct {
	Kind              FactKind           `json:"kind"`
	ToolAction        *ToolAction        `json:"tool_action,omitempty"`
	ToolResult        *ToolResult        `json:"tool_result,omitempty"`
	FileChange        *FileChange        `json:"file_change,omitempty"`
	CapabilityRequest *authority.Request `json:"capability_request,omitempty"`
	ProcessBoundary   *ProcessBoundary   `json:"process_boundary,omitempty"`
	WorkerOutput      *WorkerOutput      `json:"worker_output,omitempty"`
	ExecutionFailure  *ExecutionFailure  `json:"execution_failure,omitempty"`
	RepairCheckpoint  *RepairCheckpoint  `json:"repair_checkpoint,omitempty"`
}

func NewToolActionFact(toolName, path string) Fact {
	return Fact{Kind: FactToolAction, ToolAction: &ToolAction{ToolName: toolName, Path: path}}
}

func NewToolResultFact(toolName, output string, err error) Fact {
	fact := Fact{Kind: FactToolResult, ToolResult: &ToolResult{ToolName: toolName, Output: secrets.Redact(output)}}
	if err != nil {
		fact.ToolResult.Error = secrets.RedactError(err)
	}
	return fact
}

func NewFileChangeFact(path, change string) Fact {
	item := fileChange(path, change)
	return Fact{Kind: FactFileChange, FileChange: &item}
}

func fileChange(path, change string) FileChange {
	return FileChange{Path: path, Change: secrets.Redact(change)}
}

func NewCapabilityRequestFact(request authority.Request) Fact {
	copy := request
	copy.RequiredCapabilities = append([]authority.Capability(nil), request.RequiredCapabilities...)
	copy.Reason = secrets.Redact(copy.Reason)
	return Fact{Kind: FactCapabilityRequest, CapabilityRequest: &copy}
}

func NewProcessBoundaryFact(command, workDir, enforcement string, writeRoots []string, network string) Fact {
	return Fact{Kind: FactProcessBoundary, ProcessBoundary: &ProcessBoundary{
		Command: secrets.Redact(command), WorkingDirectory: workDir, Enforcement: enforcement,
		WriteRoots: append([]string(nil), writeRoots...), Network: network,
	}}
}

func NewWorkerMessageFact(text string) Fact {
	return Fact{Kind: FactWorkerMessage, WorkerOutput: &WorkerOutput{Text: secrets.Redact(text)}}
}

func NewExecutionErrorFact(err error) Fact {
	message := ""
	if err != nil {
		message = secrets.RedactError(err)
	}
	return Fact{Kind: FactExecutionError, ExecutionFailure: &ExecutionFailure{Message: message}}
}

func NewSetupErrorFact(err error) Fact {
	fact := NewExecutionErrorFact(err)
	fact.ExecutionFailure.BeforeWork = true
	return fact
}

func NewRuntimeErrorFact(err error) Fact {
	fact := NewExecutionErrorFact(err)
	fact.ExecutionFailure.Origin = FailureOriginRuntime
	return fact
}

func (f Fact) Validate() error {
	payloads := 0
	for _, present := range []bool{
		f.ToolAction != nil, f.ToolResult != nil, f.FileChange != nil,
		f.CapabilityRequest != nil, f.ProcessBoundary != nil, f.WorkerOutput != nil, f.ExecutionFailure != nil,
		f.RepairCheckpoint != nil,
	} {
		if present {
			payloads++
		}
	}
	if payloads != 1 {
		return fmt.Errorf("Fact must contain exactly one payload")
	}
	switch f.Kind {
	case FactRepairCheckpoint:
		c := f.RepairCheckpoint
		if c == nil || c.Sequence < 1 || len(c.Changes) == 0 || c.Failure.ToolName == "" || c.Failure.Error == "" {
			return fmt.Errorf("repair checkpoint is incomplete")
		}
		for _, change := range c.Changes {
			if change.Path == "" || change.Change == "" {
				return fmt.Errorf("repair checkpoint change is incomplete")
			}
		}
	case FactToolAction:
		if f.ToolAction == nil || strings.TrimSpace(f.ToolAction.ToolName) == "" {
			return fmt.Errorf("tool action payload is missing")
		}
	case FactToolResult:
		if f.ToolResult == nil || strings.TrimSpace(f.ToolResult.ToolName) == "" {
			return fmt.Errorf("tool result payload is missing")
		}
	case FactFileChange:
		if f.FileChange == nil || strings.TrimSpace(f.FileChange.Path) == "" || strings.TrimSpace(f.FileChange.Change) == "" {
			return fmt.Errorf("file change payload is missing")
		}
	case FactCapabilityRequest:
		if f.CapabilityRequest == nil || strings.TrimSpace(f.CapabilityRequest.GrantID) == "" ||
			strings.TrimSpace(f.CapabilityRequest.Reason) == "" {
			return fmt.Errorf("capability request payload is missing")
		}
	case FactProcessBoundary:
		if f.ProcessBoundary == nil || strings.TrimSpace(f.ProcessBoundary.Command) == "" ||
			strings.TrimSpace(f.ProcessBoundary.WorkingDirectory) == "" ||
			(f.ProcessBoundary.Enforcement != "sandbox" && f.ProcessBoundary.Enforcement != "host" && f.ProcessBoundary.Enforcement != "native-identity") ||
			(f.ProcessBoundary.Network != "allowed" && f.ProcessBoundary.Network != "blocked" && f.ProcessBoundary.Network != "uncontrolled") {
			return fmt.Errorf("process boundary payload is missing or invalid")
		}
		if f.ProcessBoundary.Enforcement != "sandbox" && (len(f.ProcessBoundary.WriteRoots) != 0 || f.ProcessBoundary.Network != "uncontrolled") {
			return fmt.Errorf("unconfined process cannot claim sandbox controls")
		}
	case FactWorkerMessage:
		if f.WorkerOutput == nil || strings.TrimSpace(f.WorkerOutput.Text) == "" {
			return fmt.Errorf("worker message payload is missing")
		}
	case FactExecutionError:
		if f.ExecutionFailure == nil || strings.TrimSpace(f.ExecutionFailure.Message) == "" {
			return fmt.Errorf("execution error payload is missing")
		}
		if f.ExecutionFailure.Origin != "" && f.ExecutionFailure.Origin != FailureOriginRuntime {
			return fmt.Errorf("execution error origin is invalid")
		}
	default:
		return fmt.Errorf("unknown Fact kind %q", f.Kind)
	}
	return nil
}
