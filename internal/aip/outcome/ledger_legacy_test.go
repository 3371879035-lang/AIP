package outcome

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestAuthenticatedAcceptanceWithoutEvidenceCannotClaimVerification(t *testing.T) {
	governor := NewGovernor()
	for _, strength := range []VerificationStrength{Unverified, PartiallyVerified, Verified} {
		wire := acceptanceWire{OwnerID: governor.owner.ID(), ID: "acceptance", RunID: "run", RunLineageID: "lineage", AttemptID: "attempt", ContractRevisionID: "contract", ContractIdentity: "sha256:contract", Strength: strength}
		if strength != Verified {
			wire.UnmetConditions = []string{"result: unavailable"}
		}
		wire.AuthTag = sign(governor.owner, wireWithoutAcceptanceTag(wire))
		data, err := json.Marshal(wire)
		if err != nil {
			t.Fatal(err)
		}
		_, err = governor.RestoreAcceptance(data)
		if (err == nil) != (strength == Unverified) {
			t.Fatalf("zero-evidence strength %q: %v", strength, err)
		}
	}
}

func TestRestoreDeliveryAcceptsAuthenticatedP1Record(t *testing.T) {
	governor := NewGovernor()
	wire := legacyDeliveryWire{
		OwnerID: governor.owner.ID(), ID: "delivery-legacy", RunID: "run-legacy", RunLineageID: "lineage-legacy",
		AttemptID: "attempt-legacy", AcceptanceID: "acceptance-legacy", CandidateID: "candidate-legacy",
		CandidatePath: filepath.Join(t.TempDir(), "candidate"), CandidateHash: "sha256:legacy",
		Strength: Verified, Status: DeliveryCandidate, Version: 1,
	}
	unsigned := wire
	unsigned.AuthTag = ""
	wire.AuthTag = sign(governor.owner, unsigned)
	data, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := governor.RestoreDelivery(data)
	if err != nil {
		t.Fatalf("restore authenticated P1 Delivery: %v", err)
	}
	if restored.DestinationPath() != wire.CandidatePath || restored.CandidatePath() != wire.CandidatePath {
		t.Fatalf("legacy Delivery migration = %+v", restored)
	}
}

func TestRestoreDeliveryDoesNotTreatCorruptP2RecordAsLegacy(t *testing.T) {
	governor := NewGovernor()
	wire := deliveryWire{
		OwnerID: governor.owner.ID(), ID: "delivery-current", RunID: "run-current", RunLineageID: "lineage-current",
		AttemptID: "attempt-current", AcceptanceID: "acceptance-current", CandidateID: "candidate-current",
		CandidatePath: filepath.Join(t.TempDir(), "candidate"), CandidateHash: "sha256:current",
		DestinationPath: filepath.Join(t.TempDir(), "source"), Strength: Verified, Status: DeliveryCandidate, Version: 1,
		AuthTag: "corrupt",
	}
	data, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := governor.RestoreDelivery(data); err == nil {
		t.Fatal("corrupt P2 Delivery fell back to the P1 format")
	}
}

func TestRestoreDeliveryPreservesAuthenticatedLegacySuccessorChain(t *testing.T) {
	governor := NewGovernor()
	candidate := legacyDeliveryWire{
		OwnerID: governor.owner.ID(), ID: "delivery-legacy-chain", RunID: "run-legacy-chain", RunLineageID: "lineage-legacy-chain",
		AttemptID: "attempt-legacy-chain", AcceptanceID: "acceptance-legacy-chain", CandidateID: "candidate-legacy-chain",
		CandidatePath: filepath.Join(t.TempDir(), "candidate"), CandidateHash: "sha256:legacy-chain",
		Strength: Verified, Status: DeliveryCandidate, Version: 1,
	}
	unsignedCandidate := candidate
	candidate.AuthTag = sign(governor.owner, unsignedCandidate)
	delivered := candidate
	delivered.Status = Delivered
	delivered.Version = 2
	delivered.PredecessorTag = candidate.AuthTag
	unsignedDelivered := delivered
	unsignedDelivered.AuthTag = ""
	delivered.AuthTag = sign(governor.owner, unsignedDelivered)

	candidateData, err := json.Marshal(candidate)
	if err != nil {
		t.Fatal(err)
	}
	deliveredData, err := json.Marshal(delivered)
	if err != nil {
		t.Fatal(err)
	}
	restoredCandidate, err := governor.RestoreDelivery(candidateData)
	if err != nil {
		t.Fatal(err)
	}
	restoredDelivered, err := governor.RestoreDelivery(deliveredData)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateDeliverySuccessor(restoredCandidate, restoredDelivered); err != nil {
		t.Fatalf("authenticated legacy successor chain was rejected: %v", err)
	}
}
