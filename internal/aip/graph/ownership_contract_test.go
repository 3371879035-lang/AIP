package graph

import (
	"reflect"
	"testing"
)

func TestOwnershipContractRunSnapshotPersistsAuthorityAndEvidence(t *testing.T) {
	typeOf := reflect.TypeOf(RunSnapshot{})
	for _, field := range []string{"Authority", "EvidenceIDs"} {
		if _, ok := typeOf.FieldByName(field); !ok {
			t.Fatalf("RunSnapshot has no %s field; checkpoint cannot restore full AIP work state", field)
		}
	}
}
