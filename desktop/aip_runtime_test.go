package main

import (
	"path/filepath"
	"testing"

	"reasonix/internal/aip/authority"
)

func TestDesktopAuthorityControlsCompileToOneAIPSelection(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	for _, test := range []struct {
		mode    string
		profile authority.Profile
	}{
		{mode: "ask", profile: authority.Custom},
		{mode: "auto", profile: authority.Auto},
		{mode: "yolo", profile: authority.FullAccess},
	} {
		selection := desktopAuthoritySelection(test.mode, root)
		if selection.Profile != test.profile {
			t.Fatalf("%s profile = %q", test.mode, selection.Profile)
		}
		scope, err := authority.CompileSelection(selection, root, nil)
		if err != nil {
			t.Fatalf("%s: %v", test.mode, err)
		}
		grant, err := authority.NewGovernor().NewGrant(authority.GrantSpec{
			ID: "authority-1", RunID: "run-1", RunLineageID: "lineage-1",
			ToolPolicy: scope.ToolPolicy, Capabilities: scope.Capabilities,
			ReadRoots: scope.ReadRoots, ReadFiles: scope.ReadFiles,
			DisclosureRoots: scope.DisclosureRoots, DisclosureFiles: scope.DisclosureFiles,
			WriteRoots: scope.WriteRoots,
		})
		if err != nil {
			t.Fatalf("%s grant: %v", test.mode, err)
		}
		if !grant.AllowsReadPath(outside) || !grant.AllowsDisclosurePath(outside) {
			t.Fatalf("%s unexpectedly restricts ordinary reads", test.mode)
		}
		if grant.AllowsWritePath(outside) {
			t.Fatalf("%s silently grants writes outside the task workspace", test.mode)
		}
	}
}
