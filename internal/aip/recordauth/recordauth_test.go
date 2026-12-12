package recordauth_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"reasonix/internal/aip/recordauth"
)

func TestPrivateFilterOnlyHidesThisStoresSigningKeys(t *testing.T) {
	var owners []*recordauth.Owner
	var keys []string
	for range 3 {
		owner, material, err := recordauth.NewPersistableOwner()
		if err != nil {
			t.Fatal(err)
		}
		var stored struct{ Key string }
		if err := json.Unmarshal(material, &stored); err != nil {
			t.Fatal(err)
		}
		owners = append(owners, owner)
		keys = append(keys, stored.Key)
	}
	filter := recordauth.PrivateTextFilter(owners...)
	public := owners[0].ID() + " " + owners[1].Sign([]byte("reference"))
	if filter(public) != public {
		t.Fatal("ordinary hashes must not be hidden")
	}
	for _, key := range keys {
		if strings.Contains(strings.ToLower(filter(key+" "+strings.ToUpper(key))), key) {
			t.Fatal("a signing key was retained")
		}
	}
}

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
