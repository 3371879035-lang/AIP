// Package recordauth provides content authentication for AIP-owned records.
// It has no knowledge of Run, Authority, Evidence, or product policy.
package recordauth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

type Owner struct {
	id  string
	key [32]byte
}

func NewOwner() *Owner {
	owner := &Owner{}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(fmt.Sprintf("create AIP record owner identity: %v", err))
	}
	owner.id = hex.EncodeToString(id[:])
	if _, err := rand.Read(owner.key[:]); err != nil {
		panic(fmt.Sprintf("create AIP record authentication key: %v", err))
	}
	return owner
}

func (o *Owner) ID() string {
	if o == nil {
		return ""
	}
	return o.id
}

func (o *Owner) Owns(other *Owner) bool {
	return o != nil && o == other
}

func (o *Owner) Sign(data []byte) string {
	if o == nil {
		panic("AIP record owner is required")
	}
	mac := hmac.New(sha256.New, o.key[:])
	_, _ = mac.Write(data)
	return "sha256:" + hex.EncodeToString(mac.Sum(nil))
}

func (o *Owner) Verify(tag string, data []byte) bool {
	if o == nil || !strings.HasPrefix(tag, "sha256:") {
		return false
	}
	want, err := hex.DecodeString(strings.TrimPrefix(tag, "sha256:"))
	if err != nil || len(want) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, o.key[:])
	_, _ = mac.Write(data)
	return hmac.Equal(want, mac.Sum(nil))
}
