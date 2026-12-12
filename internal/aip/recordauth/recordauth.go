// Package recordauth provides content authentication for AIP-owned records.
// It has no knowledge of Run, Authority, Evidence, or product policy.
package recordauth

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type Owner struct {
	id  string
	key [32]byte
}

func NewOwner() *Owner {
	owner, _, err := NewPersistableOwner()
	if err != nil {
		panic(err)
	}
	return owner
}

type ownerMaterial struct {
	Version int    `json:"version"`
	ID      string `json:"id"`
	Key     string `json:"key"`
}

// PrivateTextFilter removes this store's literal signing keys, not unrelated
// hashes, paths or file types. It does not isolate an untrusted process.
func PrivateTextFilter(owners ...*Owner) func(string) string {
	var pairs []string
	for _, owner := range owners {
		key := hex.EncodeToString(owner.key[:])
		pairs = append(pairs, key, "[AIP private key]", strings.ToUpper(key), "[AIP private key]")
	}
	return strings.NewReplacer(pairs...).Replace
}

// NewPersistableOwner creates one authentication identity and its opaque
// persistence representation. Product modules receive only Owner; State is
// responsible for storing the returned material.
func NewPersistableOwner() (*Owner, []byte, error) {
	owner := &Owner{}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, nil, fmt.Errorf("create AIP record owner identity: %w", err)
	}
	owner.id = hex.EncodeToString(id[:])
	if _, err := rand.Read(owner.key[:]); err != nil {
		return nil, nil, fmt.Errorf("create AIP record authentication key: %w", err)
	}
	material, err := json.Marshal(ownerMaterial{Version: 1, ID: owner.id, Key: hex.EncodeToString(owner.key[:])})
	if err != nil {
		return nil, nil, fmt.Errorf("encode AIP record owner: %w", err)
	}
	return owner, material, nil
}

// RestoreOwner reconstructs an authentication identity from State-owned
// material. It does not grant product authority; Governors remain the only
// owners of typed AIP transitions.
func RestoreOwner(material []byte) (*Owner, error) {
	var wire ownerMaterial
	if err := DecodeStrict(material, &wire); err != nil {
		return nil, fmt.Errorf("decode AIP record owner: %w", err)
	}
	if wire.Version != 1 {
		return nil, fmt.Errorf("unsupported AIP record owner version %d", wire.Version)
	}
	id, err := hex.DecodeString(wire.ID)
	if err != nil || len(id) != 32 || hex.EncodeToString(id) != wire.ID {
		return nil, fmt.Errorf("invalid AIP record owner id")
	}
	key, err := hex.DecodeString(wire.Key)
	if err != nil || len(key) != 32 || hex.EncodeToString(key) != wire.Key {
		return nil, fmt.Errorf("invalid AIP record owner key")
	}
	owner := &Owner{id: wire.ID}
	copy(owner.key[:], key)
	return owner, nil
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

func DecodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("record must contain exactly one JSON value")
	}
	return nil
}
