package authority

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
)

type Profile string

const (
	Protected  Profile = "protected"
	Auto       Profile = "auto"
	FullAccess Profile = "full-access"
	Custom     Profile = "custom"
)

// WorkspaceOptions selects the editable parts of Auto. The CLI can instead
// supply a complete explicit Custom scope; the two are never merged.
type WorkspaceOptions struct {
	Ask      bool `json:"ask"`
	Commands bool `json:"commands"`
	Apply    bool `json:"apply"`
}

// Selection is a user decision, not a Worker proposal. AccessRoots extend
// writes beyond the task candidate in full-access mode. Standard local reads
// use the existing permission policy, not a per-task evidence allowlist.
type Selection struct {
	Profile     Profile
	Network     bool
	AccessRoots []string
	Custom      *Scope
	Options     *WorkspaceOptions
}

// ScopeFingerprint identifies the complete normalized product Authority
// selection without binding it to generated Grant or Run identities. It is
// used only for request idempotency; it grants no capability.
func ScopeFingerprint(scope Scope) (string, error) {
	validated, err := validateScope(scope)
	if err != nil {
		return "", err
	}
	payload := Scope{
		ToolPolicy:   validated.toolPolicy,
		Capabilities: validated.appendCapabilities(make([]Capability, 0, len(validated.capabilities))),
		ReadRoots:    append([]string(nil), validated.readRoots...), ReadFiles: append([]string(nil), validated.readFiles...),
		DisclosureRoots: append([]string(nil), validated.disclosureRoots...), DisclosureFiles: append([]string(nil), validated.disclosureFiles...),
		WriteRoots: append([]string(nil), validated.writeRoots...),
	}
	// validateScope already owns a detached policy; sorting cannot alter the caller.
	if policy := payload.ToolPolicy; policy != nil {
		for _, rules := range [][]permission.Rule{policy.Allow, policy.Ask, policy.Deny, policy.SessionAllow} {
			sort.Slice(rules, func(i, j int) bool {
				if rules[i].Tool != rules[j].Tool {
					return rules[i].Tool < rules[j].Tool
				}
				if rules[i].Subject != rules[j].Subject {
					return rules[i].Subject < rules[j].Subject
				}
				return !rules[i].Literal && rules[j].Literal
			})
		}
	}
	sort.Strings(payload.ReadRoots)
	sort.Strings(payload.ReadFiles)
	sort.Strings(payload.DisclosureRoots)
	sort.Strings(payload.DisclosureFiles)
	sort.Strings(payload.WriteRoots)
	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode normalized Authority: %w", err)
	}
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func (s Selection) IsZero() bool {
	return s.Profile == "" && !s.Network && len(s.AccessRoots) == 0 && s.Custom == nil && s.Options == nil
}

// CompileSelection is the only translation from product permission choices
// to Scope. Consumers receive the Governor's bound Grant, not profile names.
func CompileSelection(selection Selection, workspace string, inputs []work.InputSpec) (Scope, error) {
	if selection.IsZero() {
		return Scope{}, nil
	}
	var scope Scope
	if selection.Custom != nil {
		if selection.Profile != Custom || selection.Options != nil || selection.Network || len(selection.AccessRoots) != 0 {
			return Scope{}, fmt.Errorf("custom selection requires only an explicit Scope")
		}
		scope = *selection.Custom
	} else {
		if (selection.Profile == Custom) != (selection.Options != nil) || (selection.Profile != FullAccess && len(selection.AccessRoots) != 0) {
			return Scope{}, fmt.Errorf("selection contains conflicting permission fields")
		}
		policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
		switch selection.Profile {
		case Protected:
			policy.Mode = permission.Deny
		case Auto, FullAccess, Custom:
			options := WorkspaceOptions{Commands: true, Apply: true}
			if selection.Options != nil {
				options = *selection.Options
			}
			if options.Ask {
				policy.Mode = permission.Ask
			}
			scope.Capabilities = append(scope.Capabilities, WriteOrDelete)
			if options.Commands {
				scope.Capabilities = append(scope.Capabilities, ExecuteLocalProcess, UnconfinedHostProcess)
			}
			if strings.TrimSpace(workspace) != "" {
				scope.WriteRoots = append(scope.WriteRoots, workspace)
				if options.Apply {
					scope.Capabilities = append(scope.Capabilities, AutomaticDelivery)
				}
			}
		default:
			return Scope{}, fmt.Errorf("unknown authority profile %q", selection.Profile)
		}
		scope.ToolPolicy = &policy
		if selection.Profile == FullAccess {
			scope.WriteRoots = append(scope.WriteRoots, selection.AccessRoots...)
			scope.Capabilities = append(scope.Capabilities, UseCredential, ExternalEffect)
		}
		for _, input := range inputs {
			if strings.TrimSpace(input.Path) == "" {
				return Scope{}, fmt.Errorf("task input path is required")
			}
		}
		if strings.TrimSpace(workspace) != "" || len(inputs) != 0 {
			scope.Capabilities = append(scope.Capabilities, ReadLocal, DiscloseToModel)
		}
		if selection.Network {
			scope.Capabilities = append(scope.Capabilities, SendToNetwork, DiscloseToModel)
		}
	}
	validated, err := validateScope(scope)
	if err != nil {
		return Scope{}, err
	}
	return Scope{
		ToolPolicy:   validated.toolPolicy,
		Capabilities: validated.appendCapabilities(nil), ReadRoots: validated.readRoots, ReadFiles: validated.readFiles,
		DisclosureRoots: validated.disclosureRoots, DisclosureFiles: validated.disclosureFiles,
		WriteRoots: validated.writeRoots,
	}, nil
}
