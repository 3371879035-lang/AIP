package recordauth_test

import (
	"testing"

	"reasonix/internal/aip/recordauth"
)

func TestOwnerAuthenticatesContentWithoutSharingOwnership(t *testing.T) {
	owner := recordauth.NewOwner()
	other := recordauth.NewOwner()
	data := []byte("record")
	tag := owner.Sign(data)
	if !owner.Verify(tag, data) {
		t.Fatal("owner rejected its record")
	}
	if owner.Verify(tag, []byte("changed")) {
		t.Fatal("owner accepted changed content")
	}
	if other.Verify(tag, data) || owner.Owns(other) {
		t.Fatal("independent owners shared authority")
	}
}
