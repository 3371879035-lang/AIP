package outcome

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"reasonix/internal/aip/work"
)

func TestOutcomeRecordSnapshotsRemainIsolated(t *testing.T) {
	g := NewGovernor()
	acceptance := AcceptanceRecord{owner: g.owner, id: "acceptance", runID: "run", runLineageID: "lineage",
		attemptID: "attempt", contractRevisionID: "contract", contractIdentity: "sha256:contract",
		evidenceIDs: []string{"evidence"}, strength: Unverified, unmetConditions: []string{"not checked"}}
	delivery := DeliveryRecord{owner: g.owner, id: "delivery", runID: "run", runLineageID: "lineage",
		attemptID: "attempt", acceptanceID: "acceptance", candidateID: "candidate",
		candidatePath: filepath.Join(t.TempDir(), "candidate"), candidateHash: "sha256:candidate",
		destinationPath: filepath.Join(t.TempDir(), "source"), strength: Unverified,
		remainingLimits: []string{"not checked"}, status: DeliveryCandidate, version: 1,
		applicationItems: []ApplicationItem{{Path: "result.txt", Kind: work.ChangeCreate,
			CandidateHash: "sha256:result", Mode: 0600, State: ApplicationPending}}}
	for _, shape := range []string{"nil", "empty", "populated"} {
		t.Run("old-encoding/"+shape, func(t *testing.T) {
			a, d := acceptance, delivery
			if shape != "populated" {
				a.strength, d.strength = Verified, Verified
				a.unmetConditions, d.remainingLimits, d.applicationItems = nil, nil, nil
				if shape == "empty" {
					a.unmetConditions, d.remainingLimits, d.applicationItems = []string{}, []string{}, []ApplicationItem{}
				}
			}
			// The previous encoder obtained list copies through the public getters.
			aw := acceptanceWire{OwnerID: g.owner.ID(), ID: a.id, RunID: a.runID, RunLineageID: a.runLineageID,
				AttemptID: a.attemptID, ContractRevisionID: a.contractRevisionID, ContractIdentity: a.contractIdentity,
				EvidenceIDs: a.EvidenceIDs(), Strength: a.strength, UnmetConditions: a.UnmetConditions(), BlocksCompletion: a.blocksCompletion}
			aw.AuthTag = sign(g.owner, wireWithoutAcceptanceTag(aw))
			dw := d.unsignedWire()
			dw.ApplicationItems, dw.RemainingLimits = d.ApplicationItems(), d.RemainingLimits()
			dw.AuthTag = sign(g.owner, wireWithoutDeliveryTag(dw))
			for _, pair := range [][2]any{{a, aw}, {d, dw}} {
				got, err := json.Marshal(pair[0])
				if err != nil {
					t.Fatal(err)
				}
				want, err := json.Marshal(pair[1])
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("old encoding/signature changed: got=%s want=%s err=%v", got, want, err)
				}
			}
		})
	}
	for _, scenario := range []string{"acceptance", "delivery", "legacy-delivery"} {
		t.Run(scenario, func(t *testing.T) {
			var record any = acceptance
			if scenario == "delivery" {
				record = delivery
			} else if scenario == "legacy-delivery" {
				wire := legacyDeliveryWire{OwnerID: g.owner.ID(), ID: delivery.id, RunID: delivery.runID,
					RunLineageID: delivery.runLineageID, AttemptID: delivery.attemptID, AcceptanceID: delivery.acceptanceID,
					CandidateID: delivery.candidateID, CandidatePath: delivery.candidatePath, CandidateHash: delivery.candidateHash,
					Strength: delivery.strength, RemainingLimits: delivery.RemainingLimits(), Status: delivery.status, Version: 1}
				wire.AuthTag = sign(g.owner, wire)
				record = wire
			}
			encoded, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			want := bytes.Clone(encoded)
			restore := func() any {
				if scenario == "acceptance" {
					r, err := g.RestoreAcceptance(encoded)
					if err != nil {
						t.Fatal(err)
					}
					return r
				}
				r, err := g.RestoreDelivery(encoded)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			first, second := restore(), restore()
			clear(encoded)
			switch r := first.(type) {
			case AcceptanceRecord:
				r.EvidenceIDs()[0] = "changed"
				r.UnmetConditions()[0] = "changed"
			case DeliveryRecord:
				r.RemainingLimits()[0] = "changed"
				if items := r.ApplicationItems(); len(items) != 0 {
					items[0].Path = "changed"
				}
			}
			for _, r := range []any{first, second} {
				got, err := json.Marshal(r)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("snapshot or encoding changed: %s %v", got, err)
				}
			}
			switch r := first.(type) {
			case AcceptanceRecord:
				r.evidenceIDs[0], r.unmetConditions[0] = "private-change", "private-change"
			case DeliveryRecord:
				r.remainingLimits[0] = "private-change"
				if len(r.applicationItems) != 0 {
					r.applicationItems[0].Path = "private-change"
				}
			}
			got, err := json.Marshal(second)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("separate restores share data: %s %v", got, err)
			}
		})
	}
}

func TestDeliveryWirePreparationDoesNotCopyOwnedData(t *testing.T) {
	r := DeliveryRecord{owner: NewGovernor().owner, remainingLimits: []string{"not checked"},
		applicationItems: []ApplicationItem{{Path: "result.txt"}}}
	var wire deliveryWire
	allocations := testing.AllocsPerRun(100, func() { wire = r.unsignedWire() })
	if len(wire.ApplicationItems) != 1 || len(wire.RemainingLimits) != 1 {
		t.Fatal("wire lost payloads")
	}
	if allocations != 0 {
		t.Fatalf("internal wire preparation made %g redundant allocations", allocations)
	}
}
