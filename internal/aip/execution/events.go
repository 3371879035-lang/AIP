package execution

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/event"
	"reasonix/internal/tool"
)

type dispatchedTool struct {
	path string
	diff string
}

type eventFacts struct {
	workspace string
	process   processBoundaryFacts
	facts     []Fact
	dispatch  map[string]dispatchedTool
	message   string
	tools     *tool.Registry
}

type processBoundaryFacts struct {
	enforcement string
	writeRoots  []string
	network     string
}

func newEventFacts(workspace string, process processBoundaryFacts, tools *tool.Registry) *eventFacts {
	process.writeRoots = append([]string(nil), process.writeRoots...)
	return &eventFacts{workspace: workspace, process: process, dispatch: map[string]dispatchedTool{}, tools: tools}
}

func (s *eventFacts) Emit(item event.Event) {
	switch item.Kind {
	case event.ToolDispatch:
		if item.Tool.Partial || item.Tool.Refreshed {
			return
		}
		path := s.resolvePath(item.Tool.Args)
		var fileWriter bool
		if registered, ok := s.tools.Get(item.Tool.Name); ok && !registered.ReadOnly() {
			_, fileWriter = registered.(tool.Previewer)
		}
		// Opaque tools may also accept a path; their successful RPC is not
		// proof that a local file changed. File writers expose that capability.
		if fileWriter && path != "" {
			s.dispatch[item.Tool.ID] = dispatchedTool{path: path, diff: item.Tool.Diff}
		}
		s.facts = append(s.facts, NewToolActionFact(item.Tool.Name, path))
	case event.ToolResult:
		var resultErr error
		if strings.TrimSpace(item.Tool.Err) != "" {
			resultErr = errors.New(item.Tool.Err)
		}
		result := NewToolResultFact(item.Tool.Name, item.Tool.Output, resultErr)
		result.ToolResult.Complete = !item.Tool.Truncated
		result.ToolResult.ExitObserved = item.Tool.ExitObserved
		s.facts = append(s.facts, result)
		dispatch := s.dispatch[item.Tool.ID]
		delete(s.dispatch, item.Tool.ID)
		if resultErr == nil && dispatch.path != "" {
			change := strings.TrimSpace(dispatch.diff)
			if change == "" {
				change = "write completed"
			}
			s.facts = append(s.facts, NewFileChangeFact(dispatch.path, change))
		}
	case event.Message:
		if strings.TrimSpace(item.Text) != "" {
			s.message = NewWorkerMessageFact(strings.TrimSpace(item.Text)).WorkerOutput.Text
		}
	}
}

func (s *eventFacts) recordProcessBoundary(command string) {
	s.facts = append(s.facts, NewProcessBoundaryFact(
		command, s.workspace, s.process.enforcement, s.process.writeRoots, s.process.network,
	))
}

func commandFromArgs(args string) string {
	var parameters struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(args), &parameters) != nil {
		return ""
	}
	return strings.TrimSpace(parameters.Command)
}

func (s *eventFacts) recordDenial(request authority.Request) {
	s.facts = append(s.facts, NewCapabilityRequestFact(request))
}

func (s *eventFacts) recordRuntimeError(err error) {
	if err == nil {
		return
	}
	// A failed model/tool loop is not evidence of an incorrect implementation,
	// even after it has produced changes. Keep those facts without reclassifying
	// them as failed code. BeforeWork only distinguishes startup from partial work.
	failure := NewRuntimeErrorFact(err)
	failure.ExecutionFailure.BeforeWork = s.message == ""
	for _, fact := range s.facts {
		if fact.ToolAction != nil || fact.ToolResult != nil || fact.FileChange != nil || fact.WorkerOutput != nil {
			failure.ExecutionFailure.BeforeWork = false
			break
		}
	}
	s.facts = append(s.facts, failure)
}

func (s *eventFacts) result(candidateRoot string) Result {
	facts := append([]Fact(nil), s.facts...)
	if s.message != "" {
		facts = append(facts, NewWorkerMessageFact(s.message))
	}
	return Result{
		Facts:         facts,
		CandidateRoot: candidateRoot,
	}
}

func (s *eventFacts) resolvePath(args string) string {
	var parameters struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(args), &parameters) != nil || strings.TrimSpace(parameters.Path) == "" {
		return ""
	}
	path := strings.TrimSpace(parameters.Path)
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.workspace, path)
	}
	return filepath.Clean(path)
}

var _ event.Sink = (*eventFacts)(nil)
