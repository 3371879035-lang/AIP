package authority

import (
	"fmt"
	"strings"

	"reasonix/internal/aip/work"
)

type Profile string

const (
	Protected  Profile = "protected"
	Auto       Profile = "auto"
	FullAccess Profile = "full-access"
	Custom     Profile = "custom"
)

// Selection is a user decision, not a Worker proposal. AccessRoots are the
// host-resolved roots explicitly included in a full-access selection. No
// machine-wide scope is inferred from the process working directory.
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
		switch selection.Profile {
		case Protected:
		case Auto, FullAccess:
			scope.Capabilities = append(scope.Capabilities, WriteOrDelete, ExecuteLocalProcess)
		default:
			return Scope{}, fmt.Errorf("unknown authority profile %q", selection.Profile)
		}
		if selection.Profile == FullAccess {
			if len(selection.AccessRoots) == 0 {
				return Scope{}, fmt.Errorf("full access requires explicit host-resolved access roots")
			}
			scope.ReadRoots = append(scope.ReadRoots, selection.AccessRoots...)
			scope.WriteRoots = append(scope.WriteRoots, selection.AccessRoots...)
			scope.Capabilities = append(scope.Capabilities, UseCredential, ExternalEffect)
			// An unconfined process cannot honor an offline promise. Where no
			// sandbox is available the existing process gate must report that fact.
			if selection.Network {
				scope.Capabilities = append(scope.Capabilities, UnconfinedHostProcess)
			}
		}
		if strings.TrimSpace(workspace) != "" {
			scope.ReadRoots = append(scope.ReadRoots, workspace)
		}
		for _, input := range inputs {
			if strings.TrimSpace(input.Path) == "" {
				return Scope{}, fmt.Errorf("task input path is required")
			}
			scope.ReadFiles = append(scope.ReadFiles, input.Path)
		}
		if len(scope.ReadRoots)+len(scope.ReadFiles) != 0 {
			scope.Capabilities = append(scope.Capabilities, ReadLocal, DiscloseToModel)
			scope.DisclosureRoots = scope.ReadRoots
			scope.DisclosureFiles = scope.ReadFiles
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
		Capabilities: capabilities, ReadRoots: validated.readRoots, ReadFiles: validated.readFiles,
		DisclosureRoots: validated.disclosureRoots, DisclosureFiles: validated.disclosureFiles,
		WriteRoots: validated.writeRoots,
	}, nil
}
