package execution

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/authority"
)

type FactKind string

const (
	FactToolAction        FactKind = "tool_action"
	FactToolResult        FactKind = "tool_result"
	FactFileChange        FactKind = "file_change"
	FactCapabilityRequest FactKind = "capability_request"
	FactWorkerMessage     FactKind = "worker_message"
	FactExecutionError    FactKind = "execution_error"
)

type ToolAction struct {
	ToolName string `json:"tool_name"`
	Path     string `json:"path,omitempty"`
}

type ToolResult struct {
	ToolName string `json:"tool_name"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

type FileChange struct {
	Path   string `json:"path"`
	Change string `json:"change"`
}

type WorkerOutput struct {
	Text string `json:"text"`
}

type ExecutionFailure struct {
	Message string `json:"message"`
}

type Fact struct {
	Kind              FactKind           `json:"kind"`
	ToolAction        *ToolAction        `json:"tool_action,omitempty"`
	ToolResult        *ToolResult        `json:"tool_result,omitempty"`
	FileChange        *FileChange        `json:"file_change,omitempty"`
	CapabilityRequest *authority.Request `json:"capability_request,omitempty"`
	WorkerOutput      *WorkerOutput      `json:"worker_output,omitempty"`
	ExecutionFailure  *ExecutionFailure  `json:"execution_failure,omitempty"`
}

func NewToolActionFact(toolName, path string) Fact {
	return Fact{Kind: FactToolAction, ToolAction: &ToolAction{ToolName: toolName, Path: path}}
}

func NewToolResultFact(toolName, output string, err error) Fact {
	fact := Fact{Kind: FactToolResult, ToolResult: &ToolResult{ToolName: toolName, Output: output}}
	if err != nil {
		fact.ToolResult.Error = err.Error()
	}
	return fact
}

func NewFileChangeFact(path, change string) Fact {
	return Fact{Kind: FactFileChange, FileChange: &FileChange{Path: path, Change: change}}
}

func NewCapabilityRequestFact(request authority.Request) Fact {
	copy := request
	copy.RequiredCapabilities = append([]authority.Capability(nil), request.RequiredCapabilities...)
	return Fact{Kind: FactCapabilityRequest, CapabilityRequest: &copy}
}

func NewWorkerMessageFact(text string) Fact {
	return Fact{Kind: FactWorkerMessage, WorkerOutput: &WorkerOutput{Text: text}}
}

func NewExecutionErrorFact(err error) Fact {
	message := ""
	if err != nil {
		message = err.Error()
	}
	return Fact{Kind: FactExecutionError, ExecutionFailure: &ExecutionFailure{Message: message}}
}

func (f Fact) Validate() error {
	payloads := 0
	for _, present := range []bool{
		f.ToolAction != nil, f.ToolResult != nil, f.FileChange != nil,
		f.CapabilityRequest != nil, f.WorkerOutput != nil, f.ExecutionFailure != nil,
	} {
		if present {
			payloads++
		}
	}
	if payloads != 1 {
		return fmt.Errorf("Fact must contain exactly one payload")
	}
	switch f.Kind {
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
	case FactWorkerMessage:
		if f.WorkerOutput == nil || strings.TrimSpace(f.WorkerOutput.Text) == "" {
			return fmt.Errorf("worker message payload is missing")
		}
	case FactExecutionError:
		if f.ExecutionFailure == nil || strings.TrimSpace(f.ExecutionFailure.Message) == "" {
			return fmt.Errorf("execution error payload is missing")
		}
	default:
		return fmt.Errorf("unknown Fact kind %q", f.Kind)
	}
	return nil
}
