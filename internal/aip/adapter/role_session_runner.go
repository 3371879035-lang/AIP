package adapter

import (
	"context"
	"fmt"
	"time"

	"reasonix/internal/control"
)

// structuredRoleCall centralizes the common isolated-session contract used by
// L1/L2/Critic roles: one primary call, one bounded format repair, then a
// validated value or an explicit failure. Role prompts and codecs stay typed
// at their call sites.
type structuredRoleCall[T any] struct {
	Options      ReasonixOptions
	Workspace    string
	Role         control.AIPRole
	Label        string
	RepairLabel  string
	ContractName string
	Prompt       string
	ReadPaths    []string
	// AllowResearch is only for an explicitly activated L2 planning span. It
	// keeps browser access out of every other structured role, including the
	// one-shot format repair below.
	AllowResearch bool
	// Timeout preserves the responsibility-specific bound for a structured
	// role. Zero keeps the normal short read-only timeout.
	Timeout time.Duration
	Parse   func(string) (T, error)
	// ShouldRepair limits the one allowed repair to malformed output. A parser
	// can also reject semantic or authority violations; those must stop rather
	// than being misrepresented as a recoverable formatting problem.
	ShouldRepair   func(error) bool
	RepairPrompt   func(string, error) (string, error)
	RepairFallback func(error, error) (T, error)
}

// structuredRoleResult records the public output and isolated-session receipts
// for one role invocation. A repair deliberately has a different session from
// the original response, while both transcripts remain auditable.
type structuredRoleResult[T any] struct {
	Value      T
	SessionID  string
	Transcript string
}

func runStructuredRoleWithReceipt[T any](ctx context.Context, call structuredRoleCall[T]) (structuredRoleResult[T], error) {
	primary, err := call.Options.readOnlyResultWithResearchTimeout(ctx, call.Workspace, call.Role, call.Label, call.Prompt, call.AllowResearch, call.Timeout, call.ReadPaths...)
	if err != nil {
		return structuredRoleResult[T]{SessionID: primary.SessionID, Transcript: primary.Transcript}, err
	}
	value, parseErr := call.Parse(primary.Output)
	if parseErr == nil {
		return structuredRoleResult[T]{Value: value, SessionID: primary.SessionID, Transcript: primary.Transcript}, nil
	}
	if call.RepairPrompt == nil || (call.ShouldRepair != nil && !call.ShouldRepair(parseErr)) {
		return structuredRoleResult[T]{SessionID: primary.SessionID, Transcript: primary.Transcript}, parseErr
	}
	repairPrompt, err := call.RepairPrompt(primary.Output, parseErr)
	if err != nil {
		return structuredRoleResult[T]{SessionID: primary.SessionID, Transcript: primary.Transcript}, err
	}
	repaired, repairErr := call.Options.readOnlyResultWithResearchTimeout(ctx, call.Workspace, call.Role, call.RepairLabel, repairPrompt, false, call.Timeout, call.ReadPaths...)
	transcript := joinRoleTranscripts(primary.Transcript, repaired.Transcript)
	if repairErr != nil {
		return structuredRoleResult[T]{SessionID: repaired.SessionID, Transcript: transcript}, fmt.Errorf("%s contract repair failed after %v: %w", call.ContractName, parseErr, repairErr)
	}
	value, repairedParseErr := call.Parse(repaired.Output)
	if repairedParseErr == nil {
		return structuredRoleResult[T]{Value: value, SessionID: repaired.SessionID, Transcript: transcript}, nil
	}
	if call.RepairFallback != nil {
		fallback, fallbackErr := call.RepairFallback(parseErr, repairedParseErr)
		if fallbackErr == nil {
			return structuredRoleResult[T]{Value: fallback, SessionID: repaired.SessionID, Transcript: transcript}, nil
		}
		return structuredRoleResult[T]{SessionID: repaired.SessionID, Transcript: transcript}, fallbackErr
	}
	return structuredRoleResult[T]{SessionID: repaired.SessionID, Transcript: transcript}, fmt.Errorf("%s contract repair remained invalid after %v: %w", call.ContractName, parseErr, repairedParseErr)
}

func runStructuredRole[T any](ctx context.Context, call structuredRoleCall[T]) (T, string, error) {
	result, err := runStructuredRoleWithReceipt(ctx, call)
	return result.Value, result.SessionID, err
}

func joinRoleTranscripts(parts ...string) string {
	result := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if result != "" {
			result += "\n"
		}
		result += part
	}
	return result
}
