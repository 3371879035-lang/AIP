package authority

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"sort"
	"testing"

	"reasonix/internal/permission"
)

func selectionTestPolicy() *permission.Policy {
	rules := []permission.Rule{
		{Tool: "write_file", Subject: "z"},
		{Tool: "read_file", Subject: "a", Literal: true},
		{Tool: "read_file", Subject: "a"},
	}
	return &permission.Policy{Mode: permission.Ask,
		Allow: append([]permission.Rule(nil), rules...),
		Ask:   append([]permission.Rule(nil), rules...),
		Deny:  append([]permission.Rule(nil), rules...)}
}

func TestSelectionSnapshotsKeepPolicyOrderAndIsolation(t *testing.T) {
	for _, policy := range []*permission.Policy{nil, {}, {Allow: []permission.Rule{}}, selectionTestPolicy()} {
		scope := Scope{ToolPolicy: policy}
		before, _ := json.Marshal(scope)
		want, err := copiedSelectionFingerprint(scope)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ScopeFingerprint(scope)
		if err != nil || got != want {
			t.Fatalf("fingerprint = %q, %v; want %q", got, err, want)
		}
		after, _ := json.Marshal(scope)
		if string(after) != string(before) {
			t.Fatal("fingerprinting mutated caller policy or optional shape")
		}
		first, err := CompileSelection(Selection{Profile: Custom, Custom: &scope}, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		second, err := CompileSelection(Selection{Profile: Custom, Custom: &scope}, "", nil)
		if err != nil || !reflect.DeepEqual(first, second) || !reflect.DeepEqual(first.ToolPolicy, policy.Clone()) {
			t.Fatalf("compiled policies changed: %v", err)
		}
		if policy == nil {
			continue
		}
		originalMode := policy.Mode
		first.ToolPolicy.Mode = permission.Deny
		if policy.Mode != originalMode || second.ToolPolicy.Mode != originalMode {
			t.Fatal("compiled policy aliases caller")
		}
		for i, rules := range [][]permission.Rule{first.ToolPolicy.Allow, first.ToolPolicy.Ask, first.ToolPolicy.Deny} {
			if len(rules) == 0 {
				continue
			}
			original := [][]permission.Rule{policy.Allow, policy.Ask, policy.Deny}[i]
			other := [][]permission.Rule{second.ToolPolicy.Allow, second.ToolPolicy.Ask, second.ToolPolicy.Deny}[i]
			rules[0].Subject = "changed-returned-policy"
			if original[0].Subject != "z" || other[0].Subject != "z" {
				t.Fatal("compiled rule lists alias input or another result")
			}
			original[0].Subject = "changed-input-policy"
			if other[0].Subject != "z" {
				t.Fatal("input mutation changed an earlier compiled policy")
			}
		}
	}
}

func TestSelectionFingerprintAvoidsSecondPolicyCopy(t *testing.T) {
	scope := Scope{ToolPolicy: selectionTestPolicy()}
	measure := func(f func(Scope) (string, error)) float64 {
		return testing.AllocsPerRun(100, func() {
			if _, err := f(scope); err != nil {
				t.Fatal(err)
			}
		})
	}
	old, current := measure(copiedSelectionFingerprint), measure(ScopeFingerprint)
	t.Logf("fingerprint allocations: current %.0f, copied reference %.0f", current, old)
	if current > old-4 {
		t.Fatalf("redundant policy copy remains: current %.0f, copied reference %.0f allocations", current, old)
	}
}

// Preserve the previous encoding and copy path as an independent compatibility oracle.
func copiedSelectionFingerprint(scope Scope) (string, error) {
	v, err := validateScope(scope)
	if err != nil {
		return "", err
	}
	p := v.toolPolicy.Clone()
	if p != nil {
		for _, rules := range [][]permission.Rule{p.Allow, p.Ask, p.Deny, p.SessionAllow} {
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
	payload := Scope{ToolPolicy: p, Capabilities: v.appendCapabilities(make([]Capability, 0, len(v.capabilities))),
		ReadRoots: append([]string(nil), v.readRoots...), ReadFiles: append([]string(nil), v.readFiles...),
		DisclosureRoots: append([]string(nil), v.disclosureRoots...), DisclosureFiles: append([]string(nil), v.disclosureFiles...),
		WriteRoots: append([]string(nil), v.writeRoots...)}
	for _, paths := range [][]string{payload.ReadRoots, payload.ReadFiles, payload.DisclosureRoots, payload.DisclosureFiles, payload.WriteRoots} {
		sort.Strings(paths)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}
