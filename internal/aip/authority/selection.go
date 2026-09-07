package authority

import (
	"fmt"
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

// Selection is a user decision, not a Worker proposal. AccessRoots extend
// writes beyond the task candidate in full-access mode. Standard local reads
// use the existing permission policy, not a per-task evidence allowlist.
type Selection struct {
	Profile     Profile
	Network     bool
	AccessRoots []string
	Custom      *Scope
}

func (s Selection) IsZero() bool {
	return s.Profile == "" && !s.Network && len(s.AccessRoots) == 0 && s.Custom == nil
}

// CompileSelection is the only translation from product permission choices
// to Scope. Consumers receive the Governor's bound Grant, not profile names.
func CompileSelection(selection Selection, workspace string, inputs []work.InputSpec) (Scope, error) {
	if selection.IsZero() {
		return Scope{}, nil
	}
	var scope Scope
	if selection.Profile == Custom {
		if selection.Custom == nil || selection.Network || len(selection.AccessRoots) != 0 {
			return Scope{}, fmt.Errorf("custom selection requires only an explicit Scope")
		}
		scope = *selection.Custom
	} else {
		if selection.Custom != nil || (selection.Profile != FullAccess && len(selection.AccessRoots) != 0) {
			return Scope{}, fmt.Errorf("selection contains conflicting permission fields")
		}
		policy := permission.New("allow", nil, nil, nil).WithAllowDynamicBashFallback(true)
		switch selection.Profile {
		case Protected:
			policy.Mode = permission.Deny
		case Auto, FullAccess:
			scope.Capabilities = append(scope.Capabilities, WriteOrDelete, ExecuteLocalProcess, UnconfinedHostProcess)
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
			scope.Capabilities = append(scope.Capabilities, SendToNetwork)
		}
	}
	validated, err := validateScope(scope)
	if err != nil {
		return Scope{}, err
	}
	var capabilities []Capability
	for _, capability := range allCapabilities {
		if _, ok := validated.capabilities[capability]; ok {
			capabilities = append(capabilities, capability)
		}
	}
	return Scope{
		ToolPolicy:   cloneToolPolicy(scope.ToolPolicy),
		Capabilities: capabilities, ReadRoots: validated.readRoots, ReadFiles: validated.readFiles,
		DisclosureRoots: validated.disclosureRoots, DisclosureFiles: validated.disclosureFiles,
		WriteRoots: validated.writeRoots,
	}, nil
}
