package product_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
)

type recordingEndpoint struct {
	turns           []host.TurnRequest
	stoppedRun      string
	cancelledRun    string
	appliedRun      string
	appliedDelivery string
	answered        string
}

type inputEndpoint struct {
	*recordingEndpoint
	conversation, run, request, text string
	inputs                           []work.InputSpec
}

func (e *inputEndpoint) QueueInput(_ context.Context, conversation, run, request, text string, inputs ...work.InputSpec) error {
	e.conversation, e.run, e.request, e.text = conversation, run, request, text
	e.inputs = inputs
	return nil
}

func TestSessionWorkInputResolvesAttachmentsWithoutStartingAnotherTurn(t *testing.T) {
	endpoint := &inputEndpoint{recordingEndpoint: &recordingEndpoint{}}
	root := t.TempDir()
	session, err := product.NewSession(product.SessionOptions{Host: endpoint, ConversationID: "c", Workspace: root, Authority: authority.Selection{Profile: authority.Auto}})
	if err != nil {
		t.Fatal(err)
	}
	input := work.InputSpec{Path: "notes.docx", DisplayName: "Notes"}
	if err := session.QueueInput(context.Background(), "r", "i", "", input); err != nil {
		t.Fatal(err)
	}
	if endpoint.conversation != "c" || endpoint.run != "r" || endpoint.request != "i" || len(endpoint.turns) != 0 || len(endpoint.inputs) != 1 || endpoint.inputs[0].Path != filepath.Join(root, "notes.docx") || input.Path != "notes.docx" {
		t.Fatalf("wrong input projection: %+v", endpoint)
	}
}

func (endpoint *recordingEndpoint) HandleTurn(_ context.Context, request host.TurnRequest) (host.Receipt, error) {
	endpoint.turns = append(endpoint.turns, request)
	return host.Receipt{
		Disposition:    interaction.Run,
		ConversationID: request.ConversationID,
		RequestID:      request.RequestID,
		RunID:          "run-1",
	}, nil
}

func (endpoint *recordingEndpoint) SubscribeEvents(_ context.Context, conversationID string, _ uint64) (<-chan host.Event, func(), error) {
	channel := make(chan host.Event, 1)
	channel <- host.Event{ConversationID: conversationID, Sequence: 1, Kind: host.EventExecutionStarted, Public: "Work started."}
	close(channel)
	return channel, func() {}, nil
}

func (endpoint *recordingEndpoint) ConversationHistory(string) ([]interaction.HistoryItem, error) {
	return []interaction.HistoryItem{{TurnID: "turn-1"}}, nil
}

func (endpoint *recordingEndpoint) InspectRun(conversationID, runID string) (host.Receipt, error) {
	return host.Receipt{ConversationID: conversationID, RunID: runID}, nil
}

func (endpoint *recordingEndpoint) PendingApprovals(string) ([]host.PendingApproval, error) {
	return []host.PendingApproval{{ApprovalID: "approval-1", RunID: "run-1"}}, nil
}

func (endpoint *recordingEndpoint) AnswerApproval(_ string, approvalID string, _ bool) error {
	endpoint.answered = approvalID
	return nil
}

func (endpoint *recordingEndpoint) StopExecution(_ context.Context, _ string, runID string) error {
	endpoint.stoppedRun = runID
	return nil
}

func (endpoint *recordingEndpoint) CancelRun(_ context.Context, conversationID, runID, _ string) (host.Receipt, error) {
	endpoint.cancelledRun = runID
	return host.Receipt{ConversationID: conversationID, RunID: runID}, nil
}

func (endpoint *recordingEndpoint) ApplyDelivery(_ context.Context, conversationID, runID, deliveryID string) (host.Receipt, error) {
	endpoint.appliedRun = runID
	endpoint.appliedDelivery = deliveryID
	return host.Receipt{ConversationID: conversationID, RunID: runID, DeliveryID: deliveryID}, nil
}

func (endpoint *recordingEndpoint) ExportBackups(conversationID, runID, deliveryID, parent string) (string, error) {
	return parent, nil
}

func TestSessionSubmitsExactlyOneCorrelatedAIPTurn(t *testing.T) {
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{
		Host: endpoint, ConversationID: "conversation-1", Workspace: t.TempDir(),
		Authority: authority.Selection{Profile: authority.Auto},
	})
	if err != nil {
		t.Fatal(err)
	}
	input := work.InputSpec{Path: writeInput(t), DisplayName: "brief.txt", MediaType: "text/plain"}
	receipt, err := session.Submit(context.Background(), product.Turn{
		RequestID: "request-1", Text: "use the supplied brief", Inputs: []work.InputSpec{input},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(endpoint.turns) != 1 {
		t.Fatalf("HandleTurn calls = %d, want 1", len(endpoint.turns))
	}
	got := endpoint.turns[0]
	if got.ConversationID != "conversation-1" || got.RequestID != "request-1" || got.UserInput != "use the supplied brief" {
		t.Fatalf("correlation changed: %+v", got)
	}
	if got.Workspace != session.Workspace() || !reflect.DeepEqual(got.Authority, authority.Selection{Profile: authority.Auto}) {
		t.Fatalf("product configuration changed: %+v", got)
	}
	input.Path = filepath.Clean(input.Path)
	if !reflect.DeepEqual(got.Inputs, []work.InputSpec{input}) {
		t.Fatalf("inputs = %+v", got.Inputs)
	}
	if receipt.RunID != "run-1" || receipt.ConversationID != "conversation-1" {
		t.Fatalf("receipt = %+v", receipt)
	}
}

func TestTurnMayNarrowOrChangeTheNextAuthoritySelectionWithoutMutatingTheSessionDefault(t *testing.T) {
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{
		Host: endpoint, ConversationID: "conversation-1", Authority: authority.Selection{Profile: authority.Auto},
	})
	if err != nil {
		t.Fatal(err)
	}
	protected := authority.Selection{Profile: authority.Protected}
	if _, err := session.Submit(context.Background(), product.Turn{Text: "inspect only", Authority: &protected}); err != nil {
		t.Fatal(err)
	}
	if got := endpoint.turns[0].Authority.Profile; got != authority.Protected {
		t.Fatalf("turn Authority = %q", got)
	}
	if got := session.Authority().Profile; got != authority.Auto {
		t.Fatalf("session default Authority mutated to %q", got)
	}
}

func TestSessionPolicySnapshotsDoNotShareMutableRules(t *testing.T) {
	policy := permission.New("deny", []string{"Edit(src/**)"}, []string{"Edit(review/**)"}, []string{"Edit(private/**)"}).
		WithSessionAllow([]string{"Edit(review/approved.txt)"}).WithAllowDynamicBashFallback(true)
	want := permission.New("deny", []string{"Edit(src/**)"}, []string{"Edit(review/**)"}, []string{"Edit(private/**)"}).
		WithSessionAllow([]string{"Edit(review/approved.txt)"}).WithAllowDynamicBashFallback(true)
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{
		Host: endpoint, ConversationID: "policy-snapshots",
		Authority: authority.Selection{Profile: authority.Custom, Custom: &authority.Scope{ToolPolicy: &policy}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mutate := func(p *permission.Policy) {
		p.Mode = permission.Allow
		p.AllowDynamicBash = false
		p.Allow[0].Subject = "changed"
		p.Ask[0].Subject = "changed"
		p.Deny[0].Subject = "changed"
		p.SessionAllow[0].Subject = "changed"
	}
	mutate(&policy)
	if got := session.Authority().Custom.ToolPolicy; !reflect.DeepEqual(got, &want) {
		t.Fatalf("caller changed session policy: %+v", got)
	}
	mutate(session.Authority().Custom.ToolPolicy)
	if _, err := session.Submit(context.Background(), product.Turn{Text: "inspect"}); err != nil {
		t.Fatal(err)
	}
	if got := endpoint.turns[0].Authority.Custom.ToolPolicy; !reflect.DeepEqual(got, &want) {
		t.Fatalf("getter changed submitted policy: %+v", got)
	}
	mutate(endpoint.turns[0].Authority.Custom.ToolPolicy)
	if got := session.Authority().Custom.ToolPolicy; !reflect.DeepEqual(got, &want) {
		t.Fatalf("submitted request changed session policy: %+v", got)
	}
}

func TestSessionResolvesRelativeInputsAgainstWorkspace(t *testing.T) {
	root := t.TempDir()
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{
		Host: endpoint, ConversationID: "conversation-1", Workspace: root,
		Authority: authority.Selection{Profile: authority.Auto},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Submit(context.Background(), product.Turn{
		Text:   "inspect the attachment",
		Inputs: []work.InputSpec{{Path: filepath.Join(".aip", "attachments", "report.docx"), DisplayName: "report.docx"}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(endpoint.turns) != 1 || len(endpoint.turns[0].Inputs) != 1 {
		t.Fatalf("requests = %+v", endpoint.turns)
	}
	want := filepath.Join(root, ".aip", "attachments", "report.docx")
	if got := endpoint.turns[0].Inputs[0].Path; got != want {
		t.Fatalf("input path = %q, want %q", got, want)
	}
}

func TestSessionDoesNotOwnRunAttemptOrOutcomeState(t *testing.T) {
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{Host: endpoint, ConversationID: "conversation-1"})
	if err != nil {
		t.Fatal(err)
	}
	typeOfSession := reflect.TypeOf(*session)
	for index := 0; index < typeOfSession.NumField(); index++ {
		field := typeOfSession.Field(index)
		if field.Name == "run" || field.Name == "attempt" || field.Name == "verification" || field.Name == "delivery" || field.Name == "state" {
			t.Fatalf("product Session mirrors authoritative state in field %q", field.Name)
		}
	}
}

func TestSessionConfirmationAndContinuationRemainTypedHostActions(t *testing.T) {
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{
		Host: endpoint, ConversationID: "conversation-1", Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Submit(context.Background(), product.Turn{
		RequestID: "confirm-1", Text: "continue", ReplyToTurnID: "turn-1", ConfirmUnderstandingID: "understanding-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Continue(context.Background(), "continue-1", "run-1"); err != nil {
		t.Fatal(err)
	}
	if len(endpoint.turns) != 2 {
		t.Fatalf("HandleTurn calls = %d, want 2", len(endpoint.turns))
	}
	confirmed := endpoint.turns[0]
	if confirmed.InReplyToTurnID != "turn-1" || confirmed.ConfirmUnderstandingID != "understanding-1" {
		t.Fatalf("confirmation correlation = %+v", confirmed)
	}
	continued := endpoint.turns[1]
	if continued.ContinueRunID != "run-1" || !continued.Authority.IsZero() || continued.Workspace != "" || len(continued.Inputs) != 0 {
		t.Fatalf("continuation widened or replaced persisted Run state: %+v", continued)
	}
}

func TestSessionScopesActionsToItsConversationWithoutMirroringState(t *testing.T) {
	endpoint := &recordingEndpoint{}
	session, err := product.NewSession(product.SessionOptions{Host: endpoint, ConversationID: "conversation-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Inspect("run-1"); err != nil {
		t.Fatal(err)
	}
	if approvals, err := session.PendingApprovals(); err != nil || len(approvals) != 1 {
		t.Fatalf("approvals = %+v, %v", approvals, err)
	}
	if err := session.AnswerApproval("approval-1", true); err != nil {
		t.Fatal(err)
	}
	if err := session.Stop(context.Background(), "run-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Cancel(context.Background(), "run-1", "user cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ApplyDelivery(context.Background(), "run-1", "delivery-1"); err != nil {
		t.Fatal(err)
	}
	if endpoint.answered != "approval-1" || endpoint.stoppedRun != "run-1" || endpoint.cancelledRun != "run-1" || endpoint.appliedRun != "run-1" || endpoint.appliedDelivery != "delivery-1" {
		t.Fatalf("actions were not correlated: %+v", endpoint)
	}
}

func writeInput(t *testing.T) string {
	t.Helper()
	path := t.TempDir() + "/brief.txt"
	if err := os.WriteFile(path, []byte("brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
