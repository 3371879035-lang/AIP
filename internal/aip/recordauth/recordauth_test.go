package recordauth_test

import (
	"bytes"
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

func TestOwnerMaterialRestoresAuthenticationWithoutSharingObjectIdentity(t *testing.T) {
	owner, material, err := recordauth.NewPersistableOwner()
	if err != nil {
		t.Fatalf("NewPersistableOwner: %v", err)
	}
	restored, err := recordauth.RestoreOwner(material)
	if err != nil {
		t.Fatalf("RestoreOwner: %v", err)
	}
	data := []byte("persisted AIP record")
	if owner.ID() != restored.ID() || !restored.Verify(owner.Sign(data), data) {
		t.Fatal("restored owner did not preserve its authentication identity")
	}
	if owner.Owns(restored) {
		t.Fatal("restored owner unexpectedly shared in-memory object ownership")
	}

	changed := append([]byte(nil), material...)
	changed[len(changed)-2] ^= 1
	if _, err := recordauth.RestoreOwner(changed); err == nil {
		t.Fatal("corrupt owner material was accepted")
	}
	if bytes.Contains(material, []byte(owner.ID())) == false {
		t.Fatal("material does not identify the owner it restores")
	}
}
