package reasonix

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/execution"
	"reasonix/internal/event"
)

type dispatchedTool struct {
	name string
	path string
	diff string
}

type factSink struct {
	workspace string
	facts     []execution.Fact
	dispatch  map[string]dispatchedTool
	message   string
}

func newFactSink(workspace string) *factSink {
	return &factSink{workspace: workspace, dispatch: map[string]dispatchedTool{}}
}

func (s *factSink) Emit(item event.Event) {
	switch item.Kind {
	case event.ToolDispatch:
		if item.Tool.Partial || item.Tool.Refreshed {
			return
		}
		path := s.resolvePath(item.Tool.Args)
		s.dispatch[item.Tool.ID] = dispatchedTool{name: item.Tool.Name, path: path, diff: item.Tool.Diff}
		s.facts = append(s.facts, execution.NewToolActionFact(item.Tool.Name, path))
	case event.ToolResult:
		var resultErr error
		if strings.TrimSpace(item.Tool.Err) != "" {
			resultErr = errors.New(item.Tool.Err)
		}
		s.facts = append(s.facts, execution.NewToolResultFact(item.Tool.Name, item.Tool.Output, resultErr))
		dispatch := s.dispatch[item.Tool.ID]
		if resultErr == nil && dispatch.name != "read_file" && dispatch.path != "" {
			change := strings.TrimSpace(dispatch.diff)
			if change == "" {
				change = "write completed"
			}
			s.facts = append(s.facts, execution.NewFileChangeFact(dispatch.path, change))
		}
	case event.Message:
		if strings.TrimSpace(item.Text) != "" {
			s.message = strings.TrimSpace(item.Text)
		}
	}
}

func (s *factSink) recordDenial(request authority.Request) {
	s.facts = append(s.facts, execution.NewCapabilityRequestFact(request))
}

func (s *factSink) result(candidateRoot string) execution.Result {
	facts := append([]execution.Fact(nil), s.facts...)
	if s.message != "" {
		facts = append(facts, execution.NewWorkerMessageFact(s.message))
	}
	return execution.Result{Facts: facts, CandidateRoot: candidateRoot, WorkerMessage: s.message}
}

func (s *factSink) resolvePath(args string) string {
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

var _ event.Sink = (*factSink)(nil)
