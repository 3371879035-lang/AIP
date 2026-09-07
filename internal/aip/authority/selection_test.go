package authority_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
)

func TestSelectionProfilesPreserveTargetsAndCapabilities(t *testing.T) {
	project, external := t.TempDir(), t.TempDir()
	unselected := t.TempDir()
	input := filepath.Join(external, "arbitrary.input")
	if err := os.WriteFile(input, []byte("user input"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode                                authority.Profile
		write, process, outside, unconfined bool
	}{
		{authority.Protected, false, false, false, false},
		{authority.Auto, true, true, false, false},
		{authority.FullAccess, true, true, true, true},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			selection := authority.Selection{Profile: tc.mode, Network: true}
			if tc.mode == authority.FullAccess {
				selection.AccessRoots = []string{project, external}
			}
			scope, err := authority.CompileSelection(selection, project, []work.InputSpec{{Path: input}})
			if err != nil {
				t.Fatal(err)
			}
			run := newRun(t, "authority-1", t.TempDir())
			grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, scope)
			if err != nil {
				t.Fatal(err)
			}
			if !grant.AllowsReadPath(input) || !grant.AllowsDisclosurePath(input) {
				t.Fatal("explicit input unavailable")
			}
			if grant.AllowsReadPath(filepath.Join(external, "sibling.txt")) != tc.outside {
				t.Fatal("input file expanded to sibling authority")
			}
			if grant.AllowsWritePath(run.CandidateWorkspaceRoot()) != tc.write || grant.Allows(authority.ExecuteLocalProcess) != tc.process || grant.Allows(authority.UnconfinedHostProcess) != tc.unconfined {
				t.Fatalf("wrong capabilities: %v", grant.Capabilities())
			}
			if grant.AllowsWritePath(project) != tc.outside {
				t.Fatal("source write scope mismatch")
			}
			if grant.AllowsReadPath(unselected) || grant.AllowsDisclosurePath(unselected) || grant.AllowsWritePath(unselected) {
				t.Fatal("profile escaped the selected roots")
			}
			if !grant.Allows(authority.SendToNetwork) {
				t.Fatal("explicit network choice was lost")
			}
		})
	}
}

func TestSelectionCustomDoesNotInferDisclosureOrInputs(t *testing.T) {
	root := t.TempDir()
	custom := authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{root}}
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.Custom, Custom: &custom}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	custom.ReadRoots[0] = "changed"
	if len(scope.DisclosureRoots) != 0 || len(scope.Capabilities) != 1 || scope.ReadRoots[0] != root {
		t.Fatalf("custom scope changed: %+v", scope)
	}
}

func TestSelectionRejectsAmbiguousOrInvalidSelections(t *testing.T) {
	root := t.TempDir()
	for _, selection := range []authority.Selection{
		{Profile: "yolo"},
		{Profile: authority.FullAccess},
		{Profile: authority.FullAccess, AccessRoots: []string{" "}},
		{Profile: authority.Auto, AccessRoots: []string{root}},
		{Profile: authority.Protected, Custom: &authority.Scope{}},
		{Profile: authority.Custom},
		{Profile: authority.Custom, Network: true, Custom: &authority.Scope{}},
		{Profile: authority.Custom, Custom: &authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{""}}},
		{Profile: authority.Custom, Custom: &authority.Scope{WriteRoots: []string{root}}},
	} {
		if _, err := authority.CompileSelection(selection, root, nil); err == nil {
			t.Fatalf("accepted %+v", selection)
		}
	}
}

func TestSelectionZeroDoesNotInferAuthorityFromInputs(t *testing.T) {
	scope, err := authority.CompileSelection(authority.Selection{}, t.TempDir(), []work.InputSpec{{Path: "not-authorized"}})
	if err != nil || len(scope.Capabilities) != 0 || len(scope.ReadRoots) != 0 || len(scope.ReadFiles) != 0 {
		t.Fatalf("zero selection inferred Authority: %+v, %v", scope, err)
	}
}

func TestSelectionOfflineDoesNotGrantUnconfinedProcesses(t *testing.T) {
	root := t.TempDir()
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.FullAccess, AccessRoots: []string{root}}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cap := range scope.Capabilities {
		if cap == authority.SendToNetwork || cap == authority.UnconfinedHostProcess {
			t.Fatalf("offline choice implied %s", cap)
		}
	}
}

func TestExplicitWriteScopeSurvivesRunBindingAndPersistence(t *testing.T) {
	external := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	owner := authority.NewGovernor()
	grant, err := owner.NewRunGrant("authority-1", run, authority.Scope{Capabilities: []authority.Capability{authority.WriteOrDelete}, WriteRoots: []string{external}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := owner.RestoreGrant(data)
	if err != nil {
		t.Fatal(err)
	}
	if !restored.AllowsWritePath(external) || !restored.AllowsWritePath(run.CandidateWorkspaceRoot()) {
		t.Fatal("explicit external or candidate scope lost")
	}
	if err := authority.ValidateForRun(restored, run); err != nil {
		t.Fatal(err)
	}
}

func TestReadOnlyRunDoesNotRequireWriteAuthority(t *testing.T) {
	root := t.TempDir()
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := authority.NewGovernor().NewRunGrant("authority-1", run, authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadRoots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	if err := authority.ValidateForRun(grant, run); err != nil {
		t.Fatal(err)
	}
	if grant.Allows(authority.WriteOrDelete) {
		t.Fatal("read-only Run gained writes")
	}
}
