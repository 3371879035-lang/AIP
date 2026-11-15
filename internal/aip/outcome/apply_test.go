package outcome_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/work"
)

type memoryDeliveryJournal struct {
	mu      sync.Mutex
	records []outcome.DeliveryRecord
	failAt  int
	calls   int
}

func (j *memoryDeliveryJournal) SaveDelivery(_ context.Context, previous, next outcome.DeliveryRecord) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := outcome.ValidateDeliverySuccessor(previous, next); err != nil {
		return err
	}
	j.calls++
	if j.calls == j.failAt {
		return errors.New("simulated journal interruption")
	}
	j.records = append(j.records, next)
	return nil
}

func (j *memoryDeliveryJournal) latest() outcome.DeliveryRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.records[len(j.records)-1]
}

func (j *memoryDeliveryJournal) count() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.records)
}

func deliveryForApply(t *testing.T) (chain, *outcome.Governor, outcome.DeliveryRecord, authority.Grant) {
	t.Helper()
	current := newSucceededChain(t, "run-apply")
	governor := outcome.NewGovernor()
	finding, err := governor.RecordHarnessFinding("evidence-1", current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-1", Condition: "the report exists", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-1", current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := governor.OfferCandidate("delivery-1", current.run, current.attempt, current.candidate, acceptance, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := authority.NewGovernor()
	grant, err := ag.NewRunGrant(current.run.AuthorityGrantID(), current.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{current.candidate.SourcePath()}, DisclosureRoots: []string{current.candidate.SourcePath()},
		WriteRoots: []string{current.candidate.SourcePath()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return current, governor, delivery, grant
}

func TestApplyManagerAppliesSealedCandidateWithDurableJournal(t *testing.T) {
	current, governor, delivery, grant := deliveryForApply(t)
	journal := &memoryDeliveryJournal{}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil {
		t.Fatal(err)
	}
	if delivered.Status() != outcome.Delivered {
		t.Fatalf("status=%s items=%+v", delivered.Status(), delivered.ApplicationItems())
	}
	data, err := os.ReadFile(filepath.Join(current.candidate.SourcePath(), "result.txt"))
	if err != nil || string(data) != "candidate" {
		t.Fatalf("applied bytes=%q %v", data, err)
	}
	if journal.count() < 3 {
		t.Fatalf("application was not journaled around mutation: %d records", journal.count())
	}
}

func TestApplyManagerBacksUpUpdatesAndDeletes(t *testing.T) {
	current := succeededApplyChain(t, "run-update-delete", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "update.txt", "before")
		writeApplyFile(t, source, "delete.txt", "remove")
	}, func(candidate string) {
		writeApplyFile(t, candidate, "update.txt", "after")
		if err := os.Remove(filepath.Join(candidate, "delete.txt")); err != nil {
			t.Fatal(err)
		}
		writeApplyFile(t, candidate, "create.txt", "new")
	})
	governor, delivery, grant := applyInputs(t, current)
	journal := &memoryDeliveryJournal{}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || result.Status() != outcome.Delivered {
		t.Fatalf("application=%+v %v", result, err)
	}
	assertApplyFile(t, current.candidate.SourcePath(), "update.txt", "after")
	assertApplyFile(t, current.candidate.SourcePath(), "create.txt", "new")
	if _, err := os.Stat(filepath.Join(current.candidate.SourcePath(), "delete.txt")); !os.IsNotExist(err) {
		t.Fatalf("delete result=%v", err)
	}
	backups := 0
	for _, item := range result.ApplicationItems() {
		if item.Kind == work.ChangeCreate {
			if item.BackupPath != "" {
				t.Fatalf("create unexpectedly has backup: %+v", item)
			}
			continue
		}
		data, err := os.ReadFile(item.BackupPath)
		if err != nil {
			t.Fatalf("read backup for %s: %v", item.Path, err)
		}
		if item.Path == "update.txt" && string(data) != "before" || item.Path == "delete.txt" && string(data) != "remove" {
			t.Fatalf("backup for %s = %q", item.Path, data)
		}
		backups++
	}
	if backups != 2 {
		t.Fatalf("backup count=%d", backups)
	}
}

func TestApplyManagerSupportsFileToDirectoryReplacement(t *testing.T) {
	current := succeededApplyChain(t, "run-file-to-directory", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "entry", "baseline")
	}, func(candidate string) {
		if err := os.Remove(filepath.Join(candidate, "entry")); err != nil {
			t.Fatal(err)
		}
		writeApplyFile(t, candidate, "entry/a.txt", "candidate")
	})
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || result.Status() != outcome.Delivered {
		t.Fatalf("application=%+v %v", result, err)
	}
	assertApplyFile(t, current.candidate.SourcePath(), "entry/a.txt", "candidate")
}

func TestApplyManagerSupportsDirectoryToFileReplacement(t *testing.T) {
	current := succeededApplyChain(t, "run-directory-to-file", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "entry/a.txt", "baseline")
	}, func(candidate string) {
		if err := os.Remove(filepath.Join(candidate, "entry", "a.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(candidate, "entry")); err != nil {
			t.Fatal(err)
		}
		writeApplyFile(t, candidate, "entry", "candidate")
	})
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || result.Status() != outcome.Delivered {
		t.Fatalf("application=%+v %v", result, err)
	}
	assertApplyFile(t, current.candidate.SourcePath(), "entry", "candidate")
}

func TestApplyManagerRecordsMissingParentConflictAndContinues(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-missing-parent", source, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "before")
		writeApplyFile(t, root, "z.txt", "before")
	}, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "after")
		writeApplyFile(t, root, "z.txt", "after")
	})
	if err := os.Remove(filepath.Join(source, "sub", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "sub")); err != nil {
		t.Fatal(err)
	}
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	assertApplyFile(t, source, "z.txt", "after")
	foundConflict := false
	for _, item := range result.ApplicationItems() {
		if item.Path == "sub/a.txt" && item.State == outcome.ApplicationConflicted {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("missing parent was not recorded as a conflict: %+v", result.ApplicationItems())
	}
}

func TestApplyManagerRetryKeepsUnresolvedMissingParentConflict(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-retry-missing-parent", source, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "before")
	}, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "after")
	})
	if err := os.Remove(filepath.Join(source, "sub", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "sub")); err != nil {
		t.Fatal(err)
	}
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil {
		t.Fatal(err)
	}
	second, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, first)
	if err != nil {
		t.Fatalf("retry unresolved conflict: %v", err)
	}
	if second.Status() != outcome.DeliveryCandidate || second.ApplicationItems()[0].State != outcome.ApplicationConflicted {
		t.Fatalf("retry changed unresolved conflict: %+v", second.ApplicationItems())
	}
}

func TestApplyManagerRecognizesAlreadyDeletedSubtree(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-already-deleted-subtree", source, func(root string) {
		writeApplyFile(t, root, "sub/a.txt", "before")
	}, func(root string) {
		if err := os.Remove(filepath.Join(root, "sub", "a.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(root, "sub")); err != nil {
			t.Fatal(err)
		}
	})
	if err := os.Remove(filepath.Join(source, "sub", "a.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(source, "sub")); err != nil {
		t.Fatal(err)
	}
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || result.Status() != outcome.Delivered {
		t.Fatalf("already deleted subtree result=%s items=%+v err=%v", result.Status(), result.ApplicationItems(), err)
	}
}

func TestApplyManagerRechecksAppliedItemsBeforeResumeDelivery(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-applied-drift", source, func(root string) {
		writeApplyFile(t, root, "a.txt", "before")
		writeApplyFile(t, root, "b.txt", "before")
	}, func(root string) {
		writeApplyFile(t, root, "a.txt", "after")
		writeApplyFile(t, root, "b.txt", "after")
	})
	governor, delivery, grant := applyInputs(t, current)
	journal := &memoryDeliveryJournal{failAt: 4}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("expected simulated journal interruption")
	}
	writeApplyFile(t, source, "a.txt", "external edit")
	journal.failAt = 0
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, journal.latest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Status() == outcome.Delivered {
		t.Fatalf("declared delivered after an applied item drifted: %+v", result.ApplicationItems())
	}
	found := false
	for _, item := range result.ApplicationItems() {
		if item.Path == "a.txt" && item.State == outcome.ApplicationConflicted {
			found = true
		}
	}
	if !found {
		t.Fatalf("applied drift was not recorded: %+v", result.ApplicationItems())
	}
}

func TestApplyManagerRecoversMutationWhoseJournalCommitWasInterrupted(t *testing.T) {
	current := succeededApplyChain(t, "run-interrupted-apply", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "update.txt", "before")
		writeApplyFile(t, source, "second.txt", "before-second")
	}, func(candidate string) {
		writeApplyFile(t, candidate, "update.txt", "after")
		writeApplyFile(t, candidate, "second.txt", "after-second")
	})
	governor, delivery, grant := applyInputs(t, current)
	journal := &memoryDeliveryJournal{failAt: 3}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("application survived simulated journal interruption")
	}
	beforeResume := map[string]string{}
	for _, path := range []string{"update.txt", "second.txt"} {
		data, readErr := os.ReadFile(filepath.Join(current.candidate.SourcePath(), path))
		if readErr != nil {
			t.Fatal(readErr)
		}
		beforeResume[path] = string(data)
	}
	changed := 0
	if beforeResume["update.txt"] == "after" {
		changed++
	}
	if beforeResume["second.txt"] == "after-second" {
		changed++
	}
	if changed != 1 {
		t.Fatalf("interrupted multi-file application changed %d items: %+v", changed, beforeResume)
	}
	persisted := journal.latest()
	journal.failAt = 0
	recovered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, persisted)
	if err != nil || recovered.Status() != outcome.Delivered {
		t.Fatalf("recovery=%+v %v", recovered, err)
	}
	assertApplyFile(t, current.candidate.SourcePath(), "update.txt", "after")
	assertApplyFile(t, current.candidate.SourcePath(), "second.txt", "after-second")
}

func TestApplyManagerRecoversInterruptedFileToDirectoryReplacement(t *testing.T) {
	current := succeededApplyChain(t, "run-interrupted-replacement", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "entry", "baseline")
	}, func(candidate string) {
		if err := os.Remove(filepath.Join(candidate, "entry")); err != nil {
			t.Fatal(err)
		}
		writeApplyFile(t, candidate, "entry/a.txt", "candidate")
	})
	governor, delivery, grant := applyInputs(t, current)
	journal := &memoryDeliveryJournal{failAt: 4}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("replacement survived simulated journal interruption")
	}
	journal.failAt = 0
	recovered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, journal.latest())
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status() != outcome.Delivered {
		t.Fatalf("replacement recovery status=%s items=%+v", recovered.Status(), recovered.ApplicationItems())
	}
	assertApplyFile(t, current.candidate.SourcePath(), "entry/a.txt", "candidate")
}

func TestApplyManagerSerializesSameWorkspaceAndReportsLosingConflict(t *testing.T) {
	source := t.TempDir()
	writeApplyFile(t, source, "shared.txt", "baseline")
	left := succeededApplyChain(t, "run-left", source, nil, func(candidate string) {
		writeApplyFile(t, candidate, "shared.txt", "left")
	})
	right := succeededApplyChain(t, "run-right", source, nil, func(candidate string) {
		writeApplyFile(t, candidate, "shared.txt", "right")
	})
	leftGovernor, leftDelivery, leftGrant := applyInputs(t, left)
	rightGovernor, rightDelivery, rightGrant := applyInputs(t, right)
	journal := &memoryDeliveryJournal{}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	type applyResult struct {
		delivery outcome.DeliveryRecord
		err      error
	}
	results := make(chan applyResult, 2)
	go func() {
		delivery, err := manager.Apply(context.Background(), leftGovernor, left.run, left.attempt, left.candidate, leftGrant, leftDelivery)
		results <- applyResult{delivery: delivery, err: err}
	}()
	go func() {
		delivery, err := manager.Apply(context.Background(), rightGovernor, right.run, right.attempt, right.candidate, rightGrant, rightDelivery)
		results <- applyResult{delivery: delivery, err: err}
	}()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("concurrent apply errors: %v, %v", first.err, second.err)
	}
	delivered, conflicted := 0, 0
	for _, result := range []outcome.DeliveryRecord{first.delivery, second.delivery} {
		if result.Status() == outcome.Delivered {
			delivered++
		}
		for _, item := range result.ApplicationItems() {
			if item.State == outcome.ApplicationConflicted {
				conflicted++
			}
		}
	}
	if delivered != 1 || conflicted != 1 {
		t.Fatalf("delivered=%d conflicted=%d left=%+v right=%+v", delivered, conflicted, first.delivery, second.delivery)
	}
	data, err := os.ReadFile(filepath.Join(source, "shared.txt"))
	if err != nil || string(data) != "left" && string(data) != "right" {
		t.Fatalf("shared source=%q %v", data, err)
	}
}

func succeededApplyChain(t *testing.T, runID, source string, prepareSource, mutateCandidate func(string)) chain {
	t.Helper()
	if source == "" {
		source = t.TempDir()
	}
	if prepareSource != nil {
		prepareSource(source)
	}
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision(runID, 1, work.ContractDraft{
		Goal: "apply candidate changes", ObservableResults: []string{"changes are present"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: runID, ContractRevision: contract, AuthorityGrantID: "authority-" + runID,
		SourceWorkspace: source, CandidateWorkspaceRoot: t.TempDir(), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	mutateCandidate(candidate.WorkspacePath())
	finished, err := governor.SucceedAttempt(run, attempt, candidate, createdAt.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return chain{contract: contract, run: run, attempt: finished, candidate: candidate}
}

func applyInputs(t *testing.T, current chain) (*outcome.Governor, outcome.DeliveryRecord, authority.Grant) {
	t.Helper()
	governor := outcome.NewGovernor()
	finding, err := governor.RecordHarnessFinding("evidence-"+current.run.ID(), current.contract, current.run, current.attempt, outcome.Finding{
		ID: "finding-" + current.run.ID(), Condition: "changes are present", Required: true, Status: outcome.FindingPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	acceptance, err := governor.Evaluate("acceptance-"+current.run.ID(), current.contract, current.run, current.attempt, []outcome.EvidenceRecord{finding})
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := governor.OfferCandidate("delivery-"+current.run.ID(), current.run, current.attempt, current.candidate, acceptance, nil)
	if err != nil {
		t.Fatal(err)
	}
	ag := authority.NewGovernor()
	grant, err := ag.NewRunGrant(current.run.AuthorityGrantID(), current.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{current.candidate.SourcePath()}, DisclosureRoots: []string{current.candidate.SourcePath()},
		WriteRoots: []string{current.candidate.SourcePath()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return governor, delivery, grant
}

func writeApplyFile(t *testing.T, root, path, value string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertApplyFile(t *testing.T, root, path, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil || string(data) != want {
		t.Fatalf("%s=%q %v, want %q", path, data, err, want)
	}
}

func TestApplyManagerPreservesConflictingSource(t *testing.T) {
	current, governor, delivery, grant := deliveryForApply(t)
	path := filepath.Join(current.candidate.SourcePath(), "result.txt")
	if err := os.WriteFile(path, []byte("user change"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := &memoryDeliveryJournal{}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status() != outcome.DeliveryCandidate || len(result.ApplicationItems()) != 1 || result.ApplicationItems()[0].State != outcome.ApplicationConflicted {
		t.Fatalf("result=%+v", result)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "user change" {
		t.Fatalf("conflict was overwritten: %q %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	recovered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, result)
	if err != nil || recovered.Status() != outcome.Delivered {
		t.Fatalf("resolved conflict did not resume the same Delivery: %+v, %v", recovered, err)
	}
	assertApplyFile(t, current.candidate.SourcePath(), "result.txt", "candidate")
}

func TestApplyManagerResumesAnEmptyPlanAfterJournalInterruption(t *testing.T) {
	current := succeededApplyChain(t, "run-empty-apply", t.TempDir(), func(source string) {
		writeApplyFile(t, source, "unchanged.txt", "same")
	}, func(string) {})
	governor, delivery, grant := applyInputs(t, current)
	journal := &memoryDeliveryJournal{failAt: 2}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("empty application survived simulated confirmation interruption")
	}
	persisted := journal.latest()
	if persisted.Version() != 2 || len(persisted.ApplicationItems()) != 0 {
		t.Fatalf("persisted empty plan = version %d, items %+v", persisted.Version(), persisted.ApplicationItems())
	}
	journal.failAt = 0
	recovered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, persisted)
	if err != nil || recovered.Status() != outcome.Delivered {
		t.Fatalf("empty plan recovery = %+v, %v", recovered, err)
	}
}

func TestApplyManagerAuthorizesOnlyChangedDestinationPaths(t *testing.T) {
	source := t.TempDir()
	output := filepath.Join(source, "output")
	if err := os.Mkdir(output, 0o700); err != nil {
		t.Fatal(err)
	}
	current := succeededApplyChain(t, "run-subtree-authority", source, nil, func(candidate string) {
		writeApplyFile(t, candidate, "output/result.txt", "candidate")
	})
	governor, delivery, _ := applyInputs(t, current)
	ag := authority.NewGovernor()
	grant, err := ag.NewRunGrant(current.run.AuthorityGrantID(), current.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{source}, DisclosureRoots: []string{source}, WriteRoots: []string{output},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || result.Status() != outcome.Delivered {
		t.Fatalf("subtree application=%+v, %v", result, err)
	}
	assertApplyFile(t, source, "output/result.txt", "candidate")
}

func TestApplyManagerRejectsChangedPathOutsideAuthority(t *testing.T) {
	source := t.TempDir()
	allowed := filepath.Join(source, "output")
	if err := os.Mkdir(allowed, 0o700); err != nil {
		t.Fatal(err)
	}
	current := succeededApplyChain(t, "run-path-authority", source, nil, func(candidate string) {
		writeApplyFile(t, candidate, "outside.txt", "candidate")
	})
	governor, delivery, _ := applyInputs(t, current)
	ag := authority.NewGovernor()
	grant, err := ag.NewRunGrant(current.run.AuthorityGrantID(), current.run, authority.Scope{
		Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel, authority.WriteOrDelete},
		ReadRoots:    []string{source}, DisclosureRoots: []string{source}, WriteRoots: []string{allowed},
	})
	if err != nil {
		t.Fatal(err)
	}
	journal := &memoryDeliveryJournal{}
	manager, err := outcome.NewApplyManager(t.TempDir(), journal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery); err == nil {
		t.Fatal("application used a destination path outside Authority")
	}
	if _, err := os.Stat(filepath.Join(source, "outside.txt")); !os.IsNotExist(err) {
		t.Fatalf("unauthorized source path was created: %v", err)
	}
	if journal.count() != 0 {
		t.Fatalf("unauthorized application plan was persisted: %d records", journal.count())
	}
}

func TestApplyManagerRejectsLegacyRunWithoutAuthenticatedDestination(t *testing.T) {
	source := t.TempDir()
	writeApplyFile(t, source, "result.txt", "baseline")
	governor := work.NewGovernor()
	createdAt := time.Unix(100, 0).UTC()
	contract, err := governor.NewTaskContractRevision("run-legacy-destination", 1, work.ContractDraft{
		Goal: "apply candidate changes", ObservableResults: []string{"changes are present"},
	}, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	run, err := governor.NewRun(work.NewRunParams{
		ID: "run-legacy-destination", ContractRevision: contract,
		AuthorityGrantID: "authority-run-legacy-destination", CandidateWorkspaceRoot: t.TempDir(), CreatedAt: createdAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := governor.NewAttempt(run, 1, createdAt)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
	if err != nil {
		t.Fatal(err)
	}
	writeApplyFile(t, candidate.WorkspacePath(), "result.txt", "candidate")
	finished, err := governor.SucceedAttempt(run, attempt, candidate, createdAt.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	current := chain{contract: contract, run: run, attempt: finished, candidate: candidate}
	outcomeGovernor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply(context.Background(), outcomeGovernor, run, finished, candidate, grant, delivery); err == nil {
		t.Fatal("legacy Run without an authenticated source workspace was delivered")
	}
	assertApplyFile(t, source, "result.txt", "baseline")
}

func TestApplyManagerBackupNamespaceCannotCollideWithSourcePaths(t *testing.T) {
	source := t.TempDir()
	current := succeededApplyChain(t, "run-backup-namespace", source, func(source string) {
		writeApplyFile(t, source, "a", "before-a")
		writeApplyFile(t, source, "a.bak/x", "before-x")
	}, func(candidate string) {
		writeApplyFile(t, candidate, "a", "after-a")
		writeApplyFile(t, candidate, "a.bak/x", "after-x")
	})
	governor, delivery, grant := applyInputs(t, current)
	manager, err := outcome.NewApplyManager(t.TempDir(), &memoryDeliveryJournal{})
	if err != nil {
		t.Fatal(err)
	}
	delivered, err := manager.Apply(context.Background(), governor, current.run, current.attempt, current.candidate, grant, delivery)
	if err != nil || delivered.Status() != outcome.Delivered {
		t.Fatalf("application=%+v %v", delivered, err)
	}
	backups := map[string]string{}
	for _, item := range delivered.ApplicationItems() {
		if item.BackupPath == "" {
			continue
		}
		data, readErr := os.ReadFile(item.BackupPath)
		if readErr != nil {
			t.Fatalf("read backup for %s: %v", item.Path, readErr)
		}
		backups[item.Path] = string(data)
	}
	if backups["a"] != "before-a" || backups["a.bak/x"] != "before-x" {
		t.Fatalf("backups=%+v", backups)
	}
}
