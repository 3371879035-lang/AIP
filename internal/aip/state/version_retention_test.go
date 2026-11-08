package state

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

type retentionRecord uint64

func (r retentionRecord) Version() uint64 { return uint64(r) }

func TestVersionTraversalRetentionDoesNotSkipHistory(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for version := 1; version <= 4; version++ {
		if err := root.WriteFile(fmt.Sprintf("record-v%020d.json", version), []byte(strconv.Itoa(version)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, retain := range []bool{false, true} {
		for _, badMiddle := range []bool{false, true} {
			t.Run(fmt.Sprintf("history=%t/reject_middle=%t", retain, badMiddle), func(t *testing.T) {
				var restored, checked []uint64
				records, err := loadVersionChain(root, ".", "record-v", "Record", func(data []byte) (retentionRecord, error) {
					version, err := strconv.ParseUint(string(data), 10, 64)
					restored = append(restored, version)
					return retentionRecord(version), err
				}, func(r retentionRecord) bool { return !badMiddle || r != 2 }, func(previous, next retentionRecord) error {
					if next != previous+1 {
						return fmt.Errorf("nonadjacent predecessor")
					}
					checked = append(checked, uint64(next))
					return nil
				}, retain)
				if badMiddle {
					if err == nil || !strings.Contains(err.Error(), "path does not match record identity") || len(restored) != 2 || records != nil {
						t.Fatalf("middle rejection was skipped: records=%v restored=%v err=%v", records, restored, err)
					}
					return
				}
				wantLen := 1
				if retain {
					wantLen = 4
				}
				if err != nil || len(records) != wantLen || cap(records) != wantLen || records[len(records)-1] != 4 || len(restored) != 4 || len(checked) != 3 {
					t.Fatalf("wrong retention or incomplete traversal: records=%v cap=%d restored=%v checked=%v err=%v", records, cap(records), restored, checked, err)
				}
			})
		}
	}
}
