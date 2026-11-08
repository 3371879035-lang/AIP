package work_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestCandidateChangesPreserveEntryTransitions(t *testing.T) {
	const absent, original, modified, directory = 0, 1, 2, 3
	wants := [4][4][]work.ChangeKind{
		{nil, {work.ChangeCreate}, {work.ChangeCreate}, {work.ChangeCreateDirectory}},
		{{work.ChangeDelete}, nil, {work.ChangeUpdate}, {work.ChangeDelete, work.ChangeCreateDirectory}},
		{{work.ChangeDelete}, {work.ChangeUpdate}, nil, {work.ChangeDelete, work.ChangeCreateDirectory}},
		{{work.ChangeDeleteDirectory}, {work.ChangeDeleteDirectory, work.ChangeCreate}, {work.ChangeDeleteDirectory, work.ChangeCreate}, nil},
	}
	contents := map[int][]byte{original: {}, modified: {0, 255, 10, 13, 65}}
	put := func(t *testing.T, root string, state int) uint32 {
		t.Helper()
		if state == absent {
			return 0
		}
		path := filepath.Join(root, "entry")
		var err error
		if state == directory {
			err = os.Mkdir(path, 0700)
		} else {
			err = os.WriteFile(path, contents[state], 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return uint32(info.Mode().Perm())
	}
	for before := absent; before <= directory; before++ {
		for after := absent; after <= directory; after++ {
			t.Run(fmt.Sprintf("%d-to-%d", before, after), func(t *testing.T) {
				source := t.TempDir()
				beforeMode := put(t, source, before)
				g, run, attempt := newRunningAttempt(t, "run-change-transitions")
				candidate, err := work.NewCandidateFactory().Create(run, attempt, source)
				if err != nil {
					t.Fatal(err)
				}
				if before != absent {
					if err := os.Remove(filepath.Join(candidate.WorkspacePath(), "entry")); err != nil {
						t.Fatal(err)
					}
				}
				afterMode := put(t, candidate.WorkspacePath(), after)
				sealed, err := g.SucceedAttempt(run, attempt, candidate, time.Unix(101, 0))
				if err != nil {
					t.Fatal(err)
				}
				want := make([]work.CandidateChange, 0, len(wants[before][after]))
				for _, kind := range wants[before][after] {
					change := work.CandidateChange{Path: "entry", Kind: kind}
					switch kind {
					case work.ChangeDelete, work.ChangeUpdate:
						change.BaselineHash = fmt.Sprintf("sha256:%x", sha256.Sum256(contents[before]))
						change.BaselineMode = beforeMode
					case work.ChangeDeleteDirectory:
						change.BaselineMode = beforeMode
					}
					switch kind {
					case work.ChangeCreate, work.ChangeUpdate:
						change.CandidateHash = fmt.Sprintf("sha256:%x", sha256.Sum256(contents[after]))
						change.Mode = afterMode
					case work.ChangeCreateDirectory:
						change.Mode = afterMode
					case work.ChangeDelete:
						change.Mode = beforeMode
					}
					want = append(want, change)
				}
				for range 3 {
					got, err := work.CandidateChanges(run, sealed, candidate)
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("changes=%+v, want=%+v, err=%v", got, want, err)
					}
					for _, change := range got {
						if change.Kind != work.ChangeCreate && change.Kind != work.ChangeUpdate {
							continue
						}
						data, mode, err := work.ReadCandidateChange(candidate, change)
						if err != nil || string(data) != string(contents[after]) || uint32(mode) != afterMode {
							t.Fatalf("candidate bytes/mode changed: %x, %o, %v", data, mode, err)
						}
					}
				}
			})
		}
	}
}
