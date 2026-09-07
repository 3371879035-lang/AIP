package authority

import (
	"fmt"
	"strings"

	"reasonix/internal/permission"
)

func (scope validatedScope) allowsPath(capability Capability, path string) bool {
	if _, ok := scope.capabilities[capability]; !ok {
		return false
	}
	switch capability {
	case ReadLocal:
		return allowsReadPath(scope.toolPolicy, path, scope.readRoots, scope.readFiles)
	case DiscloseToModel:
		return allowsReadPath(scope.toolPolicy, path, scope.disclosureRoots, scope.disclosureFiles)
	case WriteOrDelete:
		return pathWithinRoots(path, scope.writeRoots)
	default:
		return false
	}
}

// The evaluator is the existing open-source permission package. These helpers
// only preserve immutable, authenticated ownership of its configuration.
func cloneToolPolicy(policy *permission.Policy) *permission.Policy {
	if policy == nil {
		return nil
	}
	copy := *policy
	copy.Allow = append([]permission.Rule(nil), policy.Allow...)
	copy.Ask = append([]permission.Rule(nil), policy.Ask...)
	copy.Deny = append([]permission.Rule(nil), policy.Deny...)
	copy.SessionAllow = append([]permission.Rule(nil), policy.SessionAllow...)
	return &copy
}

func validateToolPolicy(policy *permission.Policy) error {
	if policy == nil {
		return nil
	}
	if policy.Mode != permission.Allow && policy.Mode != permission.Ask && policy.Mode != permission.Deny {
		return fmt.Errorf("invalid tool permission mode")
	}
	if len(policy.SessionAllow) != 0 {
		return fmt.Errorf("process-local session permissions cannot be persisted as Run permissions")
	}
	return nil
}

func allowsReadPath(policy *permission.Policy, path string, roots, files []string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	if policy == nil {
		return pathWithinRoots(path, roots) || pathMatchesFiles(path, files)
	}
	if len(roots)+len(files) != 0 && !pathWithinRoots(path, roots) && !pathMatchesFiles(path, files) {
		return false
	}
	resolved, err := resolvePathWithExistingParent(path)
	if err != nil {
		return false
	}
	// Path scope is independent of tool rules: ls and artifact inspection are
	// not read_file. The Gate evaluates the actual operation with this policy.
	return resolved != ""
}
