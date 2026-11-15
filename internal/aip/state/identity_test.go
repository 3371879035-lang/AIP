package state_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"reasonix/internal/aip/state"
)

func TestStorePersistsDistinctOwnerIdentitiesAcrossInstances(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	first := state.NewStore(root)
	workOwner, err := first.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		t.Fatalf("create work owner: %v", err)
	}
	authorityOwner, err := first.LoadOrCreateOwner(ctx, state.AuthorityOwner)
	if err != nil {
		t.Fatalf("create authority owner: %v", err)
	}
	outcomeOwner, err := first.LoadOrCreateOwner(ctx, state.OutcomeOwner)
	if err != nil {
		t.Fatalf("create outcome owner: %v", err)
	}
	if workOwner.ID() == authorityOwner.ID() || workOwner.ID() == outcomeOwner.ID() || authorityOwner.ID() == outcomeOwner.ID() {
		t.Fatal("record domains share an owner identity")
	}

	second := state.NewStore(root)
	restored, err := second.LoadOrCreateOwner(ctx, state.WorkOwner)
	if err != nil {
		t.Fatalf("restore work owner: %v", err)
	}
	data := []byte("cross-process record")
	if restored.ID() != workOwner.ID() || !restored.Verify(workOwner.Sign(data), data) {
		t.Fatal("independent store did not restore the persisted work identity")
	}
	if restored.Owns(workOwner) {
		t.Fatal("independent store reused an in-memory owner pointer")
	}
	if _, err := second.LoadOrCreateOwner(ctx, state.OwnerKind("worker")); err == nil {
		t.Fatal("unknown owner domain was accepted")
	}
}

func TestConcurrentStoresConvergeOnOneOwnerIdentity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	const count = 16
	ids := make(chan string, count)
	errs := make(chan error, count)
	var group sync.WaitGroup
	for index := 0; index < count; index++ {
		group.Add(1)
		go func() {
			defer group.Done()
			owner, err := state.NewStore(root).LoadOrCreateOwner(ctx, state.WorkOwner)
			if err != nil {
				errs <- err
				return
			}
			ids <- owner.ID()
		}()
	}
	group.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent LoadOrCreateOwner: %v", err)
	}
	var want string
	for id := range ids {
		if want == "" {
			want = id
		}
		if id != want {
			t.Fatalf("concurrent owners diverged: %q != %q", id, want)
		}
	}
}

func TestConcurrentOwnerDomainsShareDirectoryCreation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	kinds := []state.OwnerKind{state.WorkOwner, state.AuthorityOwner, state.OutcomeOwner}
	start := make(chan struct{})
	errs := make(chan error, len(kinds))
	var group sync.WaitGroup
	for _, kind := range kinds {
		kind := kind
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_, err := state.NewStore(root).LoadOrCreateOwner(ctx, kind)
			errs <- err
		}()
	}
	close(start)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent owner domain initialization: %v", err)
		}
	}
}

func TestStoreRejectsCorruptOwnerMaterial(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store := state.NewStore(root)
	if _, err := store.LoadOrCreateOwner(ctx, state.WorkOwner); err != nil {
		t.Fatalf("create work owner: %v", err)
	}
	path := filepath.Join(root, "owners", "work.owner")
	if err := os.WriteFile(path, []byte(`{"version":1,"id":"broken","key":"broken"}`), 0o600); err != nil {
		t.Fatalf("corrupt owner material: %v", err)
	}
	if _, err := state.NewStore(root).LoadOrCreateOwner(ctx, state.WorkOwner); err == nil {
		t.Fatal("corrupt persisted owner material was accepted")
	}
}
