package outcome

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"reasonix/internal/aip/work"
)

func TestDeliveryEncodingPreservesApplicationAndAuthenticationFields(t *testing.T) {
	g := NewGovernor()
	for _, strength := range []VerificationStrength{Verified, PartiallyVerified, Unverified} {
		t.Run(string(strength), func(t *testing.T) {
			root := t.TempDir()
			record := DeliveryRecord{
				owner: g.owner, id: "delivery-original", runID: "run-original", runLineageID: "lineage-original",
				attemptID: "attempt-original", acceptanceID: "acceptance-original", candidateID: "candidate-original",
				candidatePath: filepath.Join(root, "candidate"), candidateHash: "sha256:candidate",
				destinationPath: filepath.Join(root, "source"), applicationPlanned: true,
				applicationItems: []ApplicationItem{{Path: "report.txt", Kind: work.ChangeUpdate,
					BaselineHash: "sha256:baseline", BaselineMode: 0o600, CandidateHash: "sha256:result", Mode: 0o640,
					State: ApplicationApplied, BackupPath: filepath.Join(root, "backup"), Detail: "applied with backup"}},
				strength: strength, status: Delivered, version: 4, predecessorTag: "sha256:previous",
			}
			if strength != Verified {
				record.remainingLimits = []string{"remote service not checked"}
			}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			restored, err := g.RestoreDelivery(data)
			if err != nil || !reflect.DeepEqual(record, restored) {
				t.Fatalf("Delivery lost persisted fields: error=%v\nwant=%+v\ngot=%+v", err, record, restored)
			}
			var wire map[string]json.RawMessage
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatal(err)
			}
			var tag string
			if err := json.Unmarshal(wire["auth_tag"], &tag); err != nil || tag == "" || tag != record.authenticationTag() {
				t.Fatalf("persisted tag differs from successor reference: %v", err)
			}
			for field, original := range wire {
				wire[field] = json.RawMessage(`"tampered"`)
				if field == "version" {
					wire[field] = json.RawMessage(`99`)
				}
				changed, err := json.Marshal(wire)
				wire[field] = original
				if err != nil {
					t.Fatal(err)
				}
				if _, err := g.RestoreDelivery(changed); err == nil {
					t.Fatalf("accepted tampered %s", field)
				} else if field == "version" && !strings.Contains(err.Error(), "authentication failed") {
					t.Fatalf("version tampering did not fail authentication: %v", err)
				}
			}
		})
	}
}
