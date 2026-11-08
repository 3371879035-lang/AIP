package e2e_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/agent/testutil"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/work"
	"reasonix/internal/provider"
)

func TestInteractionExploreAcceptedWithoutRun(t *testing.T) {
	model := testutil.NewMock("explore", interactionTurn(
		`{"disposition":"explore","message":"Read-only findings."}`))
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(
		context.Background(), host.TurnRequest{UserInput: "Inspect the project."})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Explore || receipt.RunID != "" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	assertDirectoryEmpty(t, stateRoot)
}

func TestAuthorizedWebExplorationNeedsNoWorkspaceOrRun(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "retrieved public evidence") }))
	defer server.Close()
	model := testutil.NewMock("parent", testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "fetch", Name: "web_fetch", Arguments: `{"url":` + quoted(server.URL) + `}`}}}, testutil.Turn{Text: "Public information inspected."})
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{UserInput: "Read public information, no changes.", Authority: authority.Selection{Profile: authority.Protected, Network: true}})
	if err != nil || receipt.Disposition != interaction.Explore || receipt.RunID != "" {
		t.Fatalf("web exploration forced into work: %+v %v", receipt, err)
	}
	seen := false
	for _, msg := range model.Requests()[1].Messages {
		seen = seen || msg.Role == provider.RoleTool && strings.Contains(msg.Content, "retrieved public evidence")
	}
	if !seen {
		t.Fatal("product selection lost authorized networking")
	}
	assertDirectoryEmpty(t, stateRoot)
}

func TestInteractionClarifyAcceptedWithoutRun(t *testing.T) {
	model := testutil.NewMock("clarify", interactionTurn(`{
		"disposition":"clarify",
		"message":"Which result matters first?",
		"task_contract":{
			"goal":"Organize the user's idea",
			"observable_results":["One agreed next result"],
			"constraints":["Stay offline"],
			"non_goals":["No deployment"],
			"unresolved_decisions":["Which result matters first?"]
		}
	}`))
	stateRoot := t.TempDir()
	turnHost := newInteractionHost(t, model, stateRoot)
	receipt, err := turnHost.HandleTurn(
		context.Background(), host.TurnRequest{UserInput: "Help me shape an idea."})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Clarify || receipt.RunID != "" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
	assertDirectoryEmpty(t, stateRoot)
	want := &work.ContractDraft{
		Goal: "Organize the user's idea", ObservableResults: []string{"One agreed next result"},
		Constraints: []string{"Stay offline"}, NonGoals: []string{"No deployment"},
		UnresolvedDecisions: []string{"Which result matters first?"},
	}
	if !reflect.DeepEqual(receipt.Understanding, want) {
		t.Fatalf("understanding lost fields: %+v", receipt.Understanding)
	}
	for i := 0; i < 2; i++ {
		for _, values := range [][]string{receipt.Understanding.ObservableResults, receipt.Understanding.Constraints, receipt.Understanding.NonGoals, receipt.Understanding.UnresolvedDecisions} {
			values[0] = "caller changed this"
		}
		history, err := turnHost.ConversationHistory(receipt.ConversationID)
		if err != nil || len(history) != 1 || !reflect.DeepEqual(history[0].Contract, want) {
			t.Fatalf("returned understanding changed conversation history: %+v, %v", history, err)
		}
		receipt.Understanding = history[0].Contract
	}
}

func TestInteractionExploreReadsAuthorizedExternalInputWithoutRun(t *testing.T) {
	input := filepath.Join(t.TempDir(), "arbitrary-name.txt")
	if err := os.WriteFile(input, []byte("project fact 42"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("explore-read",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "inspect-1", Name: "inspect_artifact", Arguments: `{"path":` + quoted(input) + `}`,
		}}},
		interactionTurn(`{"disposition":"explore","message":"The project fact is 42."}`),
	)
	stateRoot := t.TempDir()
	receipt, err := newInteractionHost(t, model, stateRoot).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Read the supplied file before answering.",
		Inputs:    []work.InputSpec{{Path: input, MediaType: "text/plain"}},
		Authority: customSelection(authority.Scope{
			Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
			ReadFiles:       []string{input},
			DisclosureFiles: []string{input},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Explore || receipt.RunID != "" || model.CallCount() != 2 {
		t.Fatalf("receipt/calls = %+v / %d", receipt, model.CallCount())
	}
	requests := model.Requests()
	if len(requests) != 2 || !requestContains(requests[1], "project fact 42") {
		t.Fatalf("authorized file content was not returned through the tool: %#v", requests)
	}
	assertDirectoryEmpty(t, stateRoot)
}

func TestInteractionInputWithoutDisclosureNeverReachesProvider(t *testing.T) {
	input := filepath.Join(t.TempDir(), "private.txt")
	secret := "never-disclose-this"
	if err := os.WriteFile(input, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("no-disclosure", interactionTurn(`{"disposition":"explore","message":"unused"}`))
	_, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Use the supplied file.", Inputs: []work.InputSpec{{Path: input}},
		Authority: customSelection(authority.Scope{Capabilities: []authority.Capability{authority.ReadLocal}, ReadFiles: []string{input}}),
	})
	if err == nil || !strings.Contains(err.Error(), "DISCLOSE_TO_MODEL") {
		t.Fatalf("error = %v, want missing disclosure capability", err)
	}
	if model.CallCount() != 0 {
		t.Fatalf("provider calls = %d, want 0", model.CallCount())
	}
	for _, request := range model.Requests() {
		if requestContains(request, secret) {
			t.Fatal("private file content reached Provider")
		}
	}
}

func TestInteractionExploreUsesAuthorizedProjectDiscoveryWithoutWriting(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace, "notes", "project-facts.txt")
	if err := os.WriteFile(path, []byte("architecture owner: AIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("explore-project",
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "list-1", Name: "ls", Arguments: `{"path":"."}`}}},
		testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "read-1", Name: "read_file", Arguments: `{"path":"notes/project-facts.txt"}`}}},
		interactionTurn(`{"disposition":"explore","message":"AIP owns the architecture."}`),
	)
	receipt, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Inspect this project before answering.", Workspace: workspace,
		Authority: customSelection(authority.Scope{
			Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
			ReadRoots:       []string{workspace},
			DisclosureRoots: []string{workspace},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Explore || model.CallCount() != 3 {
		t.Fatalf("receipt/calls = %+v / %d", receipt, model.CallCount())
	}
	if !requestContains(model.Requests()[2], "architecture owner: AIP") {
		t.Fatal("project file contents did not reach the follow-up model request")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("read-only exploration changed source: %q, %v", after, err)
	}
}

func TestInteractionInspectsAuthorizedDocumentsWithoutUpload(t *testing.T) {
	for _, kind := range []string{"docx", "pdf"} {
		for _, scope := range []string{"project", "external", "local-only", "undisclosed"} {
			t.Run(kind+"/"+scope, func(t *testing.T) {
				workspace := t.TempDir()
				dir := workspace
				if scope != "project" {
					dir = t.TempDir()
				}
				path := filepath.Join(dir, "reference."+kind)
				const content = "document-reference-483"
				if kind == "docx" {
					writeInteractionDOCX(t, path, content)
				} else {
					writeTextPDF(t, path, content)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				policy := authority.Scope{
					Capabilities: []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
					ReadRoots:    []string{workspace}, DisclosureRoots: []string{workspace},
				}
				if scope == "external" || scope == "local-only" {
					policy.ReadFiles = []string{path}
				}
				if scope == "external" {
					policy.DisclosureFiles = []string{path}
				}
				model := testutil.NewMock("inspect-document",
					testutil.Turn{ToolCalls: []provider.ToolCall{{ID: "inspect", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`}}},
					interactionTurn(`{"disposition":"explore","message":"Inspection ended."}`),
				)
				receipt, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
					UserInput: "Inspect the existing document without changing it.", Workspace: workspace, Authority: customSelection(policy),
				})
				if err != nil || receipt.RunID != "" || model.CallCount() != 2 {
					t.Fatalf("inspection created work or extra calls: receipt=%+v err=%v calls=%d", receipt, err, model.CallCount())
				}
				observed := requestContains(model.Requests()[1], content)
				if want := scope == "project" || scope == "external"; observed != want {
					t.Fatalf("document observation=%v want=%v", observed, want)
				}
				for _, schema := range model.Requests()[0].Tools {
					if schema.Name == "bash" {
						t.Fatal("document inspection required worker Shell")
					}
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("inspection changed the document")
				}
			})
		}
	}
}

func TestInteractionExploreExtractsAuthorizedExternalDOCXWithoutShell(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requirements.docx")
	writeInteractionDOCX(t, path, "Training requirement from Word")
	model := testutil.NewMock("explore-docx",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "inspect-docx", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`,
		}}},
		interactionTurn(`{"disposition":"explore","message":"I read the Word requirement."}`),
	)
	receipt, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Read this Word file before deciding what is missing.",
		Inputs:    []work.InputSpec{{Path: path, MediaType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document"}},
		Authority: authority.Selection{Profile: authority.Protected},
	})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Disposition != interaction.Explore || model.CallCount() != 2 ||
		!requestContains(model.Requests()[1], "Training requirement from Word") {
		t.Fatalf("DOCX interaction did not use extracted text: receipt=%+v requests=%#v", receipt, model.Requests())
	}
	for _, request := range model.Requests() {
		for _, schema := range request.Tools {
			if schema.Name == "bash" {
				t.Fatal("DOCX exploration registered shell")
			}
		}
	}
}

func TestInteractionExplorePreservesAuthorizedImageChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diagram.png")
	imageBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}
	if err := os.WriteFile(path, imageBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("explore-image",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "inspect-image", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`,
		}}},
		interactionTurn(`{"disposition":"explore","message":"The image was delivered through the model image channel."}`),
	)
	_, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Inspect this image if the selected model supports vision.",
		Inputs:    []work.InputSpec{{Path: path, MediaType: "image/png"}},
		Authority: exactInputScope(path),
	})
	if err != nil {
		t.Fatal(err)
	}
	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(requests))
	}
	foundImage := false
	for _, message := range requests[1].Messages {
		if message.Role == provider.RoleTool && len(message.Images) == 1 && strings.HasPrefix(message.Images[0], "data:image/png;base64,") {
			foundImage = true
		}
	}
	if !foundImage {
		t.Fatal("authorized image was not preserved on the structural image channel")
	}
}

func TestInteractionExploreReportsUnavailablePDFExtractionAsCapabilityFact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scanned-or-damaged.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7\nnot a valid text-layer PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	model := testutil.NewMock("explore-pdf-unavailable",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "inspect-pdf", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`,
		}}},
		interactionTurn(`{"disposition":"explore","message":"The PDF text could not be extracted with the available local capability."}`),
	)
	_, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Inspect this PDF, and be honest if local extraction cannot read it.",
		Inputs:    []work.InputSpec{{Path: path, MediaType: "application/pdf"}},
		Authority: exactInputScope(path),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := model.Requests()[1]
	if !requestContains(request, "text extraction unavailable") || requestContains(request, "outside approved evidence") {
		t.Fatalf("PDF capability fact was misclassified: %+v", request.Messages)
	}
}

func TestInteractionExploreExtractsTextLayerPDFWhenLocalCapabilityExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "text-layer.pdf")
	writeTextPDF(t, path, "PDF requirement 73")
	model := testutil.NewMock("explore-text-pdf",
		testutil.Turn{ToolCalls: []provider.ToolCall{{
			ID: "inspect-pdf", Name: "inspect_artifact", Arguments: `{"path":` + quoted(path) + `}`,
		}}},
		interactionTurn(`{"disposition":"explore","message":"The PDF requirement is 73."}`),
	)
	_, err := newInteractionHost(t, model, t.TempDir()).HandleTurn(context.Background(), host.TurnRequest{
		UserInput: "Read this text-layer PDF.", Inputs: []work.InputSpec{{Path: path, MediaType: "application/pdf"}},
		Authority: exactInputScope(path),
	})
	if err != nil {
		t.Fatal(err)
	}
	request := model.Requests()[1]
	if requestContains(request, "text extraction unavailable") {
		t.Skip("host has no installed local text-layer PDF extraction capability")
	}
	if !requestContains(request, "PDF requirement 73") {
		t.Fatalf("text-layer PDF contents did not reach Provider: %+v", request.Messages)
	}
}

func exactInputScope(path string) authority.Selection {
	return customSelection(authority.Scope{
		Capabilities:    []authority.Capability{authority.ReadLocal, authority.DiscloseToModel},
		ReadFiles:       []string{path},
		DisclosureFiles: []string{path},
	})
}

func TestInteractionCorrectionInvalidatesTheOldUnderstanding(t *testing.T) {
	model := testutil.NewMock("correction",
		interactionTurn(`{
			"disposition":"clarify",
			"message":"Should the result be a report?",
			"task_contract":{
				"goal":"Create a report.",
				"observable_results":["A report exists."],
				"unresolved_decisions":["Should the result be a report?"]
			}
		}`),
		interactionTurn(`{
			"disposition":"clarify",
			"message":"Should the result be an interactive tool?",
			"task_contract":{
				"goal":"Create an interactive tool, not a report.",
				"observable_results":["The user can interact with the result."],
				"non_goals":["Do not produce only a report."],
				"unresolved_decisions":["Should the result be an interactive tool?"]
			}
		}`),
		interactionTurn(`{"disposition":"chat","message":"unused"}`),
	)
	turnHost := newInteractionHost(t, model, t.TempDir())
	first, err := turnHost.HandleTurn(context.Background(), host.TurnRequest{UserInput: "Build something useful."})
	if err != nil {
		t.Fatal(err)
	}
	secondRequest := host.TurnRequest{UserInput: "No, I need an interactive tool rather than a report."}
	secondRequest.InReplyToTurnID = first.TurnID
	second, err := turnHost.HandleTurn(context.Background(), secondRequest)
	if err != nil {
		t.Fatal(err)
	}
	if first.UnderstandingID == "" || second.UnderstandingID == "" || first.UnderstandingID == second.UnderstandingID {
		t.Fatalf("understandings were not revised: first=%+v second=%+v", first, second)
	}
	stale := host.TurnRequest{UserInput: "Confirm the old report interpretation."}
	stale.InReplyToTurnID = second.TurnID
	stale.ConfirmUnderstandingID = first.UnderstandingID
	if _, err := turnHost.HandleTurn(context.Background(), stale); !errors.Is(err, interaction.ErrInteractionSemantics) {
		t.Fatalf("stale confirmation error = %v", err)
	}
	if model.CallCount() != 2 {
		t.Fatalf("stale confirmation reached Provider; calls = %d", model.CallCount())
	}
	if !requestContains(model.Requests()[1], "interactive tool rather than a report") {
		t.Fatal("user correction was not retained in the parent conversation")
	}
}

type parallelInteractionProvider struct {
	mu        sync.Mutex
	active    int
	maxActive int
	entered   int
	release   chan struct{}
	once      sync.Once
}

func newParallelInteractionProvider() *parallelInteractionProvider {
	return &parallelInteractionProvider{release: make(chan struct{})}
}

func (p *parallelInteractionProvider) Name() string { return "parallel-interaction" }

func (p *parallelInteractionProvider) Stream(ctx context.Context, request provider.Request) (<-chan provider.Chunk, error) {
	p.mu.Lock()
	p.active++
	p.entered++
	if p.active > p.maxActive {
		p.maxActive = p.active
	}
	if p.entered == 2 {
		p.once.Do(func() { close(p.release) })
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
	}
	p.mu.Lock()
	p.active--
	p.mu.Unlock()
	return chunkStream(ctx, provider.Chunk{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{
		ID: "submit", Name: "aip_submit_turn", Arguments: `{"disposition":"chat","message":"done"}`,
	}}), nil
}

func (p *parallelInteractionProvider) maximumActive() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.maxActive
}

func TestInteractionIndependentConversationsEnterProviderConcurrently(t *testing.T) {
	model := newParallelInteractionProvider()
	left := newInteractionHost(t, model, t.TempDir())
	right := newInteractionHost(t, model, t.TempDir())
	type result struct {
		receipt host.Receipt
		err     error
	}
	results := make(chan result, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, turnHost := range []*host.TurnHost{left, right} {
		turnHost := turnHost
		go func() {
			receipt, err := turnHost.HandleTurn(ctx, host.TurnRequest{UserInput: "Hello."})
			results <- result{receipt: receipt, err: err}
		}()
	}
	for range 2 {
		result := <-results
		if result.err != nil || result.receipt.Disposition != interaction.Chat {
			t.Fatalf("parallel interaction = %+v, %v", result.receipt, result.err)
		}
	}
	if model.maximumActive() != 2 {
		t.Fatalf("maximum concurrent Provider calls = %d, want 2", model.maximumActive())
	}
}

func writeInteractionDOCX(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	entry, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(entry, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>%s</w:t></w:r></w:p></w:body></w:document>`, text); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeTextPDF(t *testing.T, path, text string) {
	t.Helper()
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 6)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	stream := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET", text)
	objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	for index, object := range objects {
		offsets[index+1] = pdf.Len()
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xref := pdf.Len()
	pdf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for index := 1; index <= 5; index++ {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offsets[index])
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	if err := os.WriteFile(path, pdf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func requestContains(request provider.Request, value string) bool {
	for _, message := range request.Messages {
		if strings.Contains(message.Content, value) {
			return true
		}
	}
	return false
}
