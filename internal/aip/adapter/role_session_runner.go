package adapter

import (
	"context"
	"fmt"

	"reasonix/internal/control"
)

// structuredRoleCall centralizes the common isolated-session contract used by
// L1/L2/Critic roles: one primary call, one bounded format repair, then a
// validated value or an explicit failure. Role prompts and codecs stay typed
// at their call sites.
type structuredRoleCall[T any] struct {
	Options        ReasonixOptions
	Workspace      string
	Role           control.AIPRole
	Label          string
	RepairLabel    string
	ContractName   string
	Prompt         string
	ReadPaths      []string
	Parse          func(string) (T, error)
	RepairPrompt   func(string, error) (string, error)
	RepairFallback func(error, error) (T, error)
}

func runStructuredRole[T any](ctx context.Context, call structuredRoleCall[T]) (T, string, error) {
	var zero T
	raw, session, err := call.Options.readOnly(ctx, call.Workspace, call.Role, call.Label, call.Prompt, call.ReadPaths...)
	if err != nil {
		return zero, session, err
	}
	value, parseErr := call.Parse(raw)
	if parseErr == nil {
		return value, session, nil
	}
	if call.RepairPrompt == nil {
		return zero, session, parseErr
	}
	repairPrompt, err := call.RepairPrompt(raw, parseErr)
	if err != nil {
		return zero, session, err
	}
	repairedRaw, repairSession, repairErr := call.Options.readOnly(ctx, call.Workspace, call.Role, call.RepairLabel, repairPrompt, call.ReadPaths...)
	if repairErr != nil {
		return zero, repairSession, fmt.Errorf("%s contract repair failed after %v: %w", call.ContractName, parseErr, repairErr)
	}
	repaired, repairedParseErr := call.Parse(repairedRaw)
	if repairedParseErr == nil {
		return repaired, repairSession, nil
	}
	if call.RepairFallback != nil {
		fallback, fallbackErr := call.RepairFallback(parseErr, repairedParseErr)
		if fallbackErr == nil {
			return fallback, repairSession, nil
		}
		return zero, repairSession, fallbackErr
	}
	return zero, repairSession, fmt.Errorf("%s contract repair remained invalid after %v: %w", call.ContractName, parseErr, repairedParseErr)
}
