package work_test

import (
	"bytes"
	"testing"
	"time"

	"reasonix/internal/aip/work"
)

func TestRunFollowupPreservesCompletedRecordAndAuthenticatesAssociation(t *testing.T) {
	g := work.NewGovernor()
	running := newRun(t, g, "run-1")
	completed, err := g.CompleteRun(running, "acceptance-1", time.Unix(101, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	before := mustJSON(t, completed)
	params := work.NewRunParams{ID: "run-2", ContractRevision: newContract(t, g, "run-2"), AuthorityGrantID: "authority-2",
		CandidateWorkspaceRoot: t.TempDir(), CreatedAt: time.Unix(102, 0).UTC(), PreviousRun: &completed}
	next, err := g.NewRun(params)
	if err != nil || next.PreviousRunID() != completed.ID() || next.LineageID() == completed.LineageID() {
		t.Fatalf("followup identity: %+v %v", next, err)
	}
	if !bytes.Equal(before, mustJSON(t, completed)) {
		t.Fatal("followup mutated historical completion")
	}
	restored, err := g.RestoreRun(mustJSON(t, next))
	if err != nil || restored.PreviousRunID() != completed.ID() {
		t.Fatalf("restored association: %v", err)
	}
	tampered := bytes.Replace(mustJSON(t, next), []byte(`"previous_run_id":"run-1"`), []byte(`"previous_run_id":"run-3"`), 1)
	if _, err := g.RestoreRun(tampered); err == nil {
		t.Fatal("unsigned association accepted")
	}
	for _, variant := range []string{"running", "other-owner", "conversation", "workspace", "backdated"} {
		t.Run(variant, func(t *testing.T) {
			invalid := params
			switch variant {
			case "running":
				invalid.PreviousRun = &running
			case "other-owner":
				other := work.NewGovernor()
				parent, err := other.CompleteRun(newRun(t, other, "other-run"), "acceptance-other", time.Unix(101, 0).UTC())
				if err != nil {
					t.Fatal(err)
				}
				invalid.PreviousRun = &parent
			case "conversation":
				invalid.ConversationID = "other-conversation"
			case "workspace":
				invalid.SourceWorkspace = t.TempDir()
			case "backdated":
				invalid.CreatedAt = time.Unix(100, 0).UTC()
			}
			if _, err := g.NewRun(invalid); err == nil {
				t.Fatalf("%s followup accepted", variant)
			}
		})
	}
}
