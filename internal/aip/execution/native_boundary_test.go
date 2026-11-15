package execution

import "testing"

func TestNativeIdentityFactCannotClaimSandboxControls(t *testing.T) {
	for _, test := range []struct {
		roots   []string
		network string
		valid   bool
	}{
		{network: "uncontrolled", valid: true},
		{network: "blocked"},
		{network: "allowed"},
		{roots: []string{t.TempDir()}, network: "uncontrolled"},
	} {
		fact := NewProcessBoundaryFact("identity test", t.TempDir(), "native-identity", test.roots, test.network)
		if (fact.Validate() == nil) != test.valid {
			t.Fatalf("identity fact overstated enforcement: %+v", test)
		}
	}
}
