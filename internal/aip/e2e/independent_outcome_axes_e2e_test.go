package e2e_test

import (
	"context"
	"testing"
	"time"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/outcome"
	"reasonix/internal/aip/state"
	"reasonix/internal/aip/work"
)

type fixedFindingsHarness struct {
	findings []outcome.Finding
}

func (h fixedFindingsHarness) Verify(context.Context, outcome.VerifyRequest) ([]outcome.Finding, error) {
	return append([]outcome.Finding(nil), h.findings...), nil
}

func TestUnavailableVerificationDoesNotBlockFinishedRun(t *testing.T) {
	cases := []struct {
		name         string
		findings     []outcome.Finding
		verification outcome.VerificationStrength
	}{
		{
			name: "unverified",
			findings: []outcome.Finding{{
				ID: "external-check", Condition: "behavior in the target environment", Required: true, Status: outcome.FindingUnavailable,
			}},
			verification: outcome.Unverified,
		},
		{
			name: "partially verified",
			findings: []outcome.Finding{
				{ID: "local-check", Condition: "candidate structure", Required: true, Status: outcome.FindingPass},
				{ID: "external-check", Condition: "behavior in the target environment", Required: true, Status: outcome.FindingUnavailable},
			},
			verification: outcome.PartiallyVerified,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := copyFixture(t)
			store := state.NewStore(t.TempDir())
			workGovernor := work.NewGovernor()
			authorityGovernor := authority.NewGovernor()
			outcomeGovernor := outcome.NewGovernor()
			draft := work.ContractDraft{
				Goal:              "enable export in the application configuration",
				ObservableResults: []string{"export is enabled", "export directory is output"},
				Constraints:       []string{"preserve unrelated configuration values"},
			}
			turnHost, err := host.New(host.Dependencies{
				Decider: fixedDecider{result: interaction.Result{Disposition: interaction.Run, Message: "I will update the configuration.", Contract: &draft}},
				Engine:  newScriptedEngine(t, engineScript{WorkerMessage: "candidate prepared"}), Diagnoser: rejectingDiagnoser{},
				Harness: fixedFindingsHarness{findings: tc.findings}, Store: store,
				WorkGovernor: workGovernor, AuthorityGovernor: authorityGovernor, OutcomeGovernor: outcomeGovernor,
				CandidateRoot: t.TempDir(), Clock: &sequenceClock{next: time.Unix(100, 0).UTC()}, IDs: &sequenceIDs{},
			})
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{
				UserInput: "Enable export.", Workspace: source, Authority: runScope(source),
			})
			if err != nil {
				t.Fatal(err)
			}
			if receipt.RunStatus != work.RunCompleted || receipt.Verification != tc.verification || receipt.Delivery != outcome.DeliveryCandidate {
				t.Fatalf("receipt = status %s, verification %s, delivery %s", receipt.RunStatus, receipt.Verification, receipt.Delivery)
			}
			if receipt.View == nil || receipt.View.Candidate == "" || len(receipt.View.Limits) == 0 {
				t.Fatalf("limited candidate view = %+v", receipt.View)
			}
			acceptance, err := store.LoadAcceptance(outcomeGovernor, workGovernor, receipt.RunID, receipt.AcceptanceID)
			if err != nil {
				t.Fatal(err)
			}
			if acceptance.BlocksCompletion() {
				t.Fatal("unavailable verification was persisted as a Run blocker")
			}
		})
	}
}
