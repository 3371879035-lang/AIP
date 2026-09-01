package contract

import (
	"reflect"
	"testing"
)

func requireOwnershipField(t *testing.T, value any, name string) {
	t.Helper()
	typeOf := reflect.TypeOf(value)
	if _, ok := typeOf.FieldByName(name); !ok {
		t.Fatalf("%s has no %s field required by the AIP ownership contract", typeOf.Name(), name)
	}
}

func TestOwnershipContractRunStatusHasIndependentAxes(t *testing.T) {
	for _, field := range []string{"RunState", "DeliveryState", "VerificationState"} {
		requireOwnershipField(t, AIPRunStatus{}, field)
	}
}

func TestOwnershipContractAuthoritySeparatesCapabilitiesAndInputs(t *testing.T) {
	for _, field := range []string{"Profile", "Capabilities", "Inputs"} {
		requireOwnershipField(t, AuthorityEnvelope{}, field)
	}
}
