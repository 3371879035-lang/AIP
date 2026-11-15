package state

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"reasonix/internal/aip/recordauth"
)

type OwnerKind string

const (
	WorkOwner      OwnerKind = "work"
	AuthorityOwner OwnerKind = "authority"
	OutcomeOwner   OwnerKind = "outcome"
)

func (kind OwnerKind) valid() bool {
	switch kind {
	case WorkOwner, AuthorityOwner, OutcomeOwner:
		return true
	default:
		return false
	}
}

// LoadOrCreateOwner preserves the authentication identity of one existing AIP
// record domain across process restarts. The state directory remains the only
// persistence model; these files authenticate its typed records.
func (s *Store) LoadOrCreateOwner(ctx context.Context, kind OwnerKind) (*recordauth.Owner, error) {
	if err := contextError(ctx); err != nil {
		return nil, err
	}
	if !kind.valid() {
		return nil, fmt.Errorf("unknown AIP record owner kind %q", kind)
	}
	root, err := s.openRoot(true)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// owners is one direct child of the already-open state root. A single
	// create-if-absent operation avoids Windows MkdirAll races when independent
	// AIP sessions start concurrently; the direct-directory check below remains
	// the authority against links or non-directories.
	if err := root.Mkdir("owners", 0o700); err != nil && !os.IsExist(err) {
		return nil, fmt.Errorf("create record owners directory: %w", err)
	}
	if err := requireDirectDirectory(root, "owners"); err != nil {
		return nil, err
	}
	name := filepath.Join("owners", string(kind)+".owner")
	if owner, loadErr := loadOwner(root, name); loadErr == nil {
		return owner, nil
	} else if !os.IsNotExist(loadErr) {
		return nil, loadErr
	}
	_, material, err := recordauth.NewPersistableOwner()
	if err != nil {
		return nil, err
	}
	if err := rootedAtomicCreate(root, name, material, 0o600); err != nil {
		// Another process may have won the immutable create. Its identity is the
		// only authoritative result for this state root.
		if owner, loadErr := loadOwner(root, name); loadErr == nil {
			return owner, nil
		}
		return nil, fmt.Errorf("persist %s record owner: %w", kind, err)
	}
	return loadOwner(root, name)
}

func loadOwner(root *os.Root, name string) (*recordauth.Owner, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("record owner must be a direct regular file")
	}
	material, err := root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read record owner: %w", err)
	}
	owner, err := recordauth.RestoreOwner(material)
	if err != nil {
		return nil, fmt.Errorf("restore record owner: %w", err)
	}
	return owner, nil
}
