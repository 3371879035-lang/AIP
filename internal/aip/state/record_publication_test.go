package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
)

type countedPublicationRecord struct {
	calls int
	err   error
}

func (r *countedPublicationRecord) MarshalJSON() ([]byte, error) {
	r.calls++
	return []byte(`{"value":"confirmed"}`), r.err
}

func TestRecordPublicationEncodesOnceWithoutOverwriting(t *testing.T) {
	want, err := encodeRecord(json.RawMessage(`{"value":"confirmed"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		prior      []byte
		wantError  bool
	}{
		{name: "new", path: "record.json"},
		{name: "retry", path: "record.json", prior: want},
		{name: "conflict", path: "record.json", prior: []byte("other record"), wantError: true},
		{name: "empty-conflict", path: "record.json", prior: []byte{}, wantError: true},
		{name: "missing-parent", path: "absent/record.json", wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if test.prior != nil {
				if err := root.WriteFile(test.path, test.prior, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			record := &countedPublicationRecord{}
			err = createOrRequireRecord(root, test.path, record)
			if (err != nil) != test.wantError {
				t.Fatalf("publication err=%v wantError=%v", err, test.wantError)
			}
			if test.name == "missing-parent" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("filesystem error identity lost: %v", err)
			}
			got, readErr := root.ReadFile(test.path)
			expected := want
			if test.prior != nil {
				expected = test.prior
			}
			if test.prior == nil && test.wantError {
				if !os.IsNotExist(readErr) {
					t.Fatalf("failed publication left a record: %q %v", got, readErr)
				}
			} else if readErr != nil || !bytes.Equal(got, expected) {
				t.Fatalf("persisted=%q want=%q err=%v", got, expected, readErr)
			}
			if record.calls != 1 {
				t.Fatalf("encoded the same record %d times; want 1", record.calls)
			}
		})
	}
}

func TestRecordPublicationEncodingFailureLeavesPriorUntouched(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("record.json", []byte("prior"), 0o600); err != nil {
		t.Fatal(err)
	}
	encodeErr := errors.New("encode failed")
	record := &countedPublicationRecord{err: encodeErr}
	if err := createOrRequireRecord(root, "record.json", record); !errors.Is(err, encodeErr) {
		t.Fatalf("encoding error lost: %v", err)
	}
	got, err := root.ReadFile("record.json")
	if err != nil || string(got) != "prior" || record.calls != 1 {
		t.Fatalf("prior=%q encodes=%d err=%v", got, record.calls, err)
	}
}

func TestRecordPublicationConcurrentRetriesConverge(t *testing.T) {
	directory := t.TempDir()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const writers = 12
	start := make(chan struct{})
	results := make(chan error, writers)
	for range writers {
		go func() {
			<-start
			record := &countedPublicationRecord{}
			err := createOrRequireRecord(root, "record.json", record)
			if err == nil && record.calls != 1 {
				err = fmt.Errorf("encoded %d times", record.calls)
			}
			results <- err
		}()
	}
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	want, err := encodeRecord(json.RawMessage(`{"value":"confirmed"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := root.ReadFile("record.json")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("persisted=%q err=%v", got, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "record.json" {
		t.Fatalf("publication left temporary files: %v %v", entries, err)
	}
}
