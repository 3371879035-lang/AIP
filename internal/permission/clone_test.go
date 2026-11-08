package permission

import (
	"reflect"
	"testing"
)

func TestPolicyClonePreservesDecisionsAndIsolatesRules(t *testing.T) {
	original := New("deny", []string{"Edit(src/**)"}, []string{"Edit(review/**)"}, []string{"Edit(private/**)"}).
		WithSessionAllow([]string{"Edit(review/approved.txt)"}).WithAllowDynamicBashFallback(true)
	copy := original.Clone()
	if !reflect.DeepEqual(copy, &original) {
		t.Fatalf("clone changed policy: %+v", copy)
	}
	for _, tc := range []struct {
		path string
		want Decision
	}{
		{"src/main.go", Allow}, {"review/a.txt", Ask}, {"private/a.txt", Deny},
		{"review/approved.txt", Allow}, {"elsewhere.txt", Deny},
	} {
		if got := copy.DecideSubjects("write_file", false, []string{tc.path}); got != tc.want {
			t.Errorf("cloned decision for %s = %s, want %s", tc.path, got, tc.want)
		}
	}
	copy.Allow[0].Subject = "changed-allow"
	copy.Ask[0].Subject = "changed-ask"
	copy.Deny[0].Subject = "changed-deny"
	copy.SessionAllow[0].Subject = "changed-session"
	copy.Mode = Allow
	copy.AllowDynamicBash = false
	if original.Allow[0].Subject != "src/**" || original.Ask[0].Subject != "review/**" ||
		original.Deny[0].Subject != "private/**" || original.SessionAllow[0].Subject != "review/approved.txt" ||
		original.Mode != Deny || !original.AllowDynamicBash {
		t.Fatalf("clone mutation changed original: %+v", original)
	}
}

func TestPolicyClonePreservesOptionalShape(t *testing.T) {
	var absent *Policy
	if absent.Clone() != nil {
		t.Fatal("absent policy became explicit policy")
	}
	for _, rules := range [][]Rule{nil, {}} {
		policy := &Policy{Allow: rules, Ask: rules, Deny: rules, SessionAllow: rules}
		copy := policy.Clone()
		if copy == policy || !reflect.DeepEqual(copy, &Policy{}) {
			t.Fatalf("empty rule snapshot changed historical shape: %+v", copy)
		}
	}
}
