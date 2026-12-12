package authority_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
)

func TestCapabilityProjectionsPreserveOrderAndIsolation(t *testing.T) {
	all := []authority.Capability{
		authority.ReadLocal, authority.DiscloseToModel, authority.SendToNetwork, authority.WriteOrDelete,
		authority.UseCredential, authority.ExternalEffect, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
	}
	for _, want := range [][]authority.Capability{nil, {authority.ReadLocal}, {authority.DiscloseToModel}, all} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			input := make([]authority.Capability, 0, 2*len(want))
			for i := len(want) - 1; i >= 0; i-- {
				input = append(input, want[i], want[i])
			}
			policy := permission.New("allow", nil, nil, nil)
			custom := authority.Scope{ToolPolicy: &policy, Capabilities: input}
			if len(want) == len(all) {
				custom.WriteRoots = []string{t.TempDir()}
			}
			scope, err := authority.CompileSelection(authority.Selection{Profile: authority.Custom, Custom: &custom}, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(scope.Capabilities, want) {
				t.Fatalf("compiled capabilities = %#v, want %#v", scope.Capabilities, want)
			}
			fingerprint, err := authority.ScopeFingerprint(custom)
			if err != nil {
				t.Fatal(err)
			}
			normalized, err := authority.ScopeFingerprint(scope)
			if err != nil || fingerprint != normalized {
				t.Fatalf("compiled scope changed fingerprint: %s, %s, %v", fingerprint, normalized, err)
			}
			owner := authority.NewGovernor()
			grant, err := owner.NewGrant(authority.GrantSpec{
				ID: "grant", RunID: "run", RunLineageID: "lineage", ToolPolicy: &policy,
				Capabilities: input, WriteRoots: custom.WriteRoots,
			})
			if err != nil {
				t.Fatal(err)
			}
			wantGrant := append([]authority.Capability{}, want...)
			if got := grant.Capabilities(); !reflect.DeepEqual(got, wantGrant) {
				t.Fatalf("grant capabilities = %#v, want %#v", got, wantGrant)
			} else if len(got) != 0 {
				got[0], scope.Capabilities[0], input[0] = "changed", "changed", "changed"
			}
			data, err := json.Marshal(grant)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := owner.RestoreGrant(data)
			if err != nil || !reflect.DeepEqual(restored.Capabilities(), wantGrant) {
				t.Fatalf("mutable projection changed authenticated grant: %v, %v", restored.Capabilities(), err)
			}
		})
	}
}

func TestEmptyScopeFingerprintPreservesEncoding(t *testing.T) {
	const payload = `{"ToolPolicy":null,"Capabilities":[],"ReadRoots":null,"ReadFiles":null,"DisclosureRoots":null,"DisclosureFiles":null,"WriteRoots":null}`
	want := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(payload)))
	for _, capabilities := range [][]authority.Capability{nil, {}} {
		got, err := authority.ScopeFingerprint(authority.Scope{Capabilities: capabilities})
		if err != nil || got != want {
			t.Fatalf("empty fingerprint changed: %q, want %q, %v", got, want, err)
		}
	}
}

func TestAutomaticDeliveryDoesNotExpandHistoricalOrInteractionGrants(t *testing.T) {
	root := t.TempDir()
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.Auto}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := authority.NewGovernor()
	interactionGrant, err := owner.NewInteractionGrant("interaction", "conversation", "turn", scope)
	if err != nil || interactionGrant.Allows(authority.AutomaticDelivery) {
		t.Fatalf("conversation received delivery authority: %v", err)
	}
	// The old allow-mode encoding has no automatic-delivery capability.
	scope.Capabilities = slices.DeleteFunc(scope.Capabilities, func(c authority.Capability) bool { return c == authority.AutomaticDelivery })
	run := newRun(t, "authority-1", t.TempDir())
	grant, err := owner.NewRunGrant("authority-1", run, scope)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := owner.RestoreGrant(data)
	if err != nil || restored.Allows(authority.AutomaticDelivery) || !restored.AllowsWritePath(root) {
		t.Fatalf("restore silently changed historical delivery authority: %v", err)
	}
}

func TestSelectionProfilesPreserveTargetsAndCapabilities(t *testing.T) {
	project, external := t.TempDir(), t.TempDir()
	unselected := t.TempDir()
	input := filepath.Join(external, "arbitrary.input")
	if err := os.WriteFile(input, []byte("user input"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode                                              authority.Profile
		write, process, source, externalWrite, unconfined bool
	}{
		{authority.Protected, false, false, false, false, false},
		{authority.Auto, true, true, true, false, true},
		{authority.FullAccess, true, true, true, true, true},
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
			if !grant.AllowsReadPath(filepath.Join(external, "sibling.txt")) {
				t.Fatal("standard profile restricted ordinary local reads")
			}
			if grant.AllowsWritePath(run.CandidateWorkspaceRoot()) != tc.write || grant.Allows(authority.ExecuteLocalProcess) != tc.process || grant.Allows(authority.UnconfinedHostProcess) != tc.unconfined {
				t.Fatalf("wrong capabilities: %v", grant.Capabilities())
			}
			if grant.AllowsWritePath(project) != tc.source {
				t.Fatal("source write scope mismatch")
			}
			if grant.Allows(authority.AutomaticDelivery) != tc.write {
				t.Fatal("automatic delivery differs from the selected product profile")
			}
			executionGrant, err := grant.ForCandidateExecution(project, run.CandidateWorkspaceRoot())
			if err != nil {
				t.Fatal(err)
			}
			if executionGrant.ID() != grant.ID() || executionGrant.RunID() != grant.RunID() {
				t.Fatal("execution projection changed the Authority subject")
			}
			if executionGrant.AllowsWritePath(project) {
				t.Fatal("Execution Engine retained AIP's source-application authority")
			}
			if executionGrant.AllowsWritePath(run.CandidateWorkspaceRoot()) != tc.write || executionGrant.AllowsWritePath(external) != tc.externalWrite {
				t.Fatalf("wrong execution write projection: %v", executionGrant.WriteRoots())
			}
			if !grant.AllowsReadPath(unselected) || !grant.AllowsDisclosurePath(unselected) || grant.AllowsWritePath(unselected) {
				t.Fatal("read policy and write scope were conflated")
			}
			if !grant.Allows(authority.SendToNetwork) {
				t.Fatal("explicit network choice was lost")
			}
		})
	}
}

func TestWorkspaceOptionsReuseProjectAuthority(t *testing.T) {
	root := t.TempDir()
	selection := authority.Selection{Profile: authority.Custom, Options: &authority.WorkspaceOptions{Ask: true}}
	scope, err := authority.CompileSelection(selection, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if scope.ToolPolicy.Mode != permission.Ask || !slices.Equal(scope.WriteRoots, []string{root}) ||
		!slices.Contains(scope.Capabilities, authority.WriteOrDelete) || !slices.Contains(scope.Capabilities, authority.DiscloseToModel) {
		t.Fatalf("review-only project should allow working on the candidate: %+v", scope)
	}
	for _, disabled := range []authority.Capability{authority.AutomaticDelivery, authority.ExecuteLocalProcess, authority.UnconfinedHostProcess, authority.SendToNetwork} {
		if slices.Contains(scope.Capabilities, disabled) {
			t.Errorf("unexpected %s", disabled)
		}
	}
	selection.Options = &authority.WorkspaceOptions{Commands: true, Apply: true}
	selection.Network = true
	enabled, err := authority.CompileSelection(selection, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	automatic, err := authority.CompileSelection(authority.Selection{Profile: authority.Auto, Network: true}, root, nil)
	if err != nil || !reflect.DeepEqual(enabled, automatic) {
		t.Fatalf("equivalent choices diverged from Auto: %+v, %v", enabled, err)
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

func TestSelectionOfflineDoesNotGrantNetwork(t *testing.T) {
	root := t.TempDir()
	scope, err := authority.CompileSelection(authority.Selection{Profile: authority.FullAccess, AccessRoots: []string{root}}, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cap := range scope.Capabilities {
		if cap == authority.SendToNetwork {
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

func TestScopeFingerprintIgnoresEquivalentSetOrder(t *testing.T) {
	left := authority.Scope{
		Capabilities: []authority.Capability{authority.WriteOrDelete, authority.ReadLocal},
		ReadRoots:    []string{t.TempDir(), t.TempDir()},
		WriteRoots:   []string{t.TempDir(), t.TempDir()},
	}
	right := left
	right.Capabilities = []authority.Capability{authority.ReadLocal, authority.WriteOrDelete}
	right.ReadRoots = []string{left.ReadRoots[1], left.ReadRoots[0]}
	right.WriteRoots = []string{left.WriteRoots[1], left.WriteRoots[0]}
	leftHash, err := authority.ScopeFingerprint(left)
	if err != nil {
		t.Fatal(err)
	}
	rightHash, err := authority.ScopeFingerprint(right)
	if err != nil {
		t.Fatal(err)
	}
	if leftHash != rightHash {
		t.Fatalf("equivalent scopes differ: %s != %s", leftHash, rightHash)
	}
}

func TestScopeFingerprintIgnoresEquivalentToolRuleOrder(t *testing.T) {
	leftPolicy := permission.Policy{
		Mode:  permission.Ask,
		Allow: []permission.Rule{{Tool: "read_file", Subject: "a"}, {Tool: "read_file", Subject: "b"}},
		Deny:  []permission.Rule{{Tool: "bash", Subject: "rm *"}, {Tool: "bash", Subject: "format *"}},
	}
	rightPolicy := leftPolicy
	rightPolicy.Allow = []permission.Rule{leftPolicy.Allow[1], leftPolicy.Allow[0]}
	rightPolicy.Deny = []permission.Rule{leftPolicy.Deny[1], leftPolicy.Deny[0]}
	left, err := authority.ScopeFingerprint(authority.Scope{ToolPolicy: &leftPolicy})
	if err != nil {
		t.Fatal(err)
	}
	right, err := authority.ScopeFingerprint(authority.Scope{ToolPolicy: &rightPolicy})
	if err != nil {
		t.Fatal(err)
	}
	if left != right {
		t.Fatalf("equivalent tool policies differ: %s != %s", left, right)
	}
}
