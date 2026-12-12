package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/interaction"
	"reasonix/internal/aip/model"
	"reasonix/internal/aip/product"
	"reasonix/internal/aip/work"
	"reasonix/internal/config"
	"reasonix/internal/provider"
)

// sessionAPI is the AIP shell boundary. It replaces the legacy Desktop
// Controller lifecycle; it does not wrap or preserve that lifecycle.
type sessionAPI interface {
	ConversationID() string
	Workspace() string
	Submit(context.Context, product.Turn) (host.Receipt, error)
	Continue(context.Context, string, string) (host.Receipt, error)
	Verify(context.Context, string, string) (host.Receipt, error)
	Subscribe(context.Context, uint64) (<-chan host.Event, func(), error)
	History() ([]interaction.HistoryItem, error)
	Inspect(string) (host.Receipt, error)
	PendingApprovals() ([]host.PendingApproval, error)
	AnswerApproval(string, bool) error
	Stop(context.Context, string) error
	Cancel(context.Context, string, string) (host.Receipt, error)
	ApplyDelivery(context.Context, string, string) (host.Receipt, error)
	ExportBackups(string, string, string) (string, error)
}

type sessionFactory func(context.Context, SessionRequest) (sessionAPI, error)
type eventEmitter func(string, any)

type App struct {
	ctx     context.Context
	factory sessionFactory
	emit    eventEmitter

	mu       sync.RWMutex
	sessions map[string]*sessionRecord
}

type sessionRecord struct {
	session   sessionAPI
	request   SessionRequest
	action    sync.Mutex
	cursor    uint64
	operation sync.Mutex
	cancel    context.CancelFunc
}

type SessionRequest struct {
	SessionID            string                      `json:"session_id"`
	ConversationID       string                      `json:"conversation_id,omitempty"`
	Workspace            string                      `json:"workspace"`
	Model                string                      `json:"model,omitempty"`
	Effort               string                      `json:"effort,omitempty"`
	Authority            string                      `json:"authority"`
	Network              bool                        `json:"network"`
	VerifyBeforeDelivery bool                        `json:"verify_before_delivery,omitempty"`
	AccessRoots          []string                    `json:"access_roots,omitempty"`
	WorkspaceOptions     *authority.WorkspaceOptions `json:"workspace_options,omitempty"`
}

type SessionView struct {
	SessionID        string                      `json:"session_id"`
	ConversationID   string                      `json:"conversation_id"`
	Workspace        string                      `json:"workspace"`
	Model            string                      `json:"model,omitempty"`
	Authority        string                      `json:"authority"`
	Network          bool                        `json:"network"`
	WorkspaceOptions *authority.WorkspaceOptions `json:"workspace_options"`
}

type InputRequest struct {
	Path        string `json:"path"`
	DisplayName string `json:"display_name,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
}

type SubmitRequest struct {
	RequestID              string         `json:"request_id,omitempty"`
	Text                   string         `json:"text"`
	ReplyToTurnID          string         `json:"reply_to_turn_id,omitempty"`
	ConfirmUnderstandingID string         `json:"confirm_understanding_id,omitempty"`
	Inputs                 []InputRequest `json:"inputs,omitempty"`
}

type ContinueRequest struct {
	RequestID        string `json:"request_id,omitempty"`
	RunID            string `json:"run_id"`
	VerificationOnly bool   `json:"verification_only,omitempty"`
}

type DeliveryRequest struct {
	RunID      string `json:"run_id"`
	DeliveryID string `json:"delivery_id"`
}

type ModelView struct {
	Ref     string `json:"ref"`
	Label   string `json:"label"`
	Default bool   `json:"default"`
}

func NewApp() (*App, error) {
	home, err := product.DefaultHome()
	if err != nil {
		return nil, err
	}
	layout, err := product.ResolveLayout(home)
	if err != nil {
		return nil, err
	}
	app := &App{sessions: map[string]*sessionRecord{}}
	app.factory = composeProductSession(layout.StateRoot, layout.CandidateRoot)
	app.emit = func(string, any) {}
	return app, nil
}

func newAppForTest(factory sessionFactory) *App {
	return &App{
		ctx: context.Background(), factory: factory, sessions: map[string]*sessionRecord{},
		emit: func(string, any) {},
	}
}

func (app *App) startup(ctx context.Context) { app.ctx = ctx }

func (app *App) Version() string { return version }

func (app *App) CreateSession(request SessionRequest) (SessionView, error) {
	request.SessionID = strings.TrimSpace(request.SessionID)
	if request.SessionID == "" {
		return SessionView{}, fmt.Errorf("session ID is required")
	}
	workspace, err := cleanWorkspace(request.Workspace)
	if err != nil {
		return SessionView{}, err
	}
	request.Workspace = workspace
	if strings.TrimSpace(request.Authority) == "" {
		request.Authority = string(authority.Auto)
	}

	app.mu.Lock()
	defer app.mu.Unlock()
	if existing := app.sessions[request.SessionID]; existing != nil {
		return sessionView(request.SessionID, existing), nil
	}
	session, err := app.factory(app.context(), request)
	if err != nil {
		return SessionView{}, err
	}
	record := &sessionRecord{session: session, request: request}
	app.sessions[request.SessionID] = record
	return sessionView(request.SessionID, record), nil
}

// UpdateSession recomposes execution capability while preserving AIP's
// persisted conversation identity. It replaces only shell-selected capability;
// it does not copy or reinterpret Run state in the Desktop process.
func (app *App) UpdateSession(sessionID string, next SessionRequest) (SessionView, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return SessionView{}, err
	}
	record.action.Lock()
	defer record.action.Unlock()
	next.SessionID = strings.TrimSpace(sessionID)
	next.ConversationID = record.session.ConversationID()
	if strings.TrimSpace(next.Workspace) == "" {
		next.Workspace = record.session.Workspace()
	}
	next.Workspace, err = cleanWorkspace(next.Workspace)
	if err != nil {
		return SessionView{}, err
	}
	if strings.TrimSpace(next.Authority) == "" {
		next.Authority = record.request.Authority
	}
	recomposed, err := app.factory(app.context(), next)
	if err != nil {
		return SessionView{}, err
	}
	record.session = recomposed
	record.request = next
	return sessionView(sessionID, record), nil
}

func (app *App) Submit(sessionID string, request SubmitRequest) (host.Receipt, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return host.Receipt{}, err
	}
	inputs := make([]work.InputSpec, 0, len(request.Inputs))
	for _, input := range request.Inputs {
		inputs = append(inputs, work.InputSpec(input))
	}
	return app.withEvents(record, func(ctx context.Context) (host.Receipt, error) {
		return record.session.Submit(ctx, product.Turn{
			RequestID: request.RequestID, Text: request.Text, ReplyToTurnID: request.ReplyToTurnID,
			ConfirmUnderstandingID: request.ConfirmUnderstandingID, Inputs: inputs,
		})
	})
}

func (app *App) Continue(sessionID string, request ContinueRequest) (host.Receipt, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return host.Receipt{}, err
	}
	return app.withEvents(record, func(ctx context.Context) (host.Receipt, error) {
		if request.VerificationOnly {
			return record.session.Verify(ctx, request.RequestID, request.RunID)
		}
		return record.session.Continue(ctx, request.RequestID, request.RunID)
	})
}

// QueueInput must not wait behind the action lock held by the active Submit.
func (app *App) QueueInput(sessionID, runID, requestID, text string, inputs []InputRequest) error {
	record, err := app.session(sessionID)
	if err != nil {
		return err
	}
	record.operation.Lock()
	if record.cancel == nil {
		record.operation.Unlock()
		return fmt.Errorf("work is no longer running; keep the message and submit normally")
	}
	session := record.session
	record.operation.Unlock()
	input, ok := session.(interface {
		QueueInput(context.Context, string, string, string, ...work.InputSpec) error
	})
	if !ok {
		return fmt.Errorf("work input is unavailable")
	}
	specs := make([]work.InputSpec, 0, len(inputs))
	for _, item := range inputs {
		specs = append(specs, work.InputSpec(item))
	}
	return input.QueueInput(app.context(), runID, requestID, text, specs...)
}

func (app *App) History(sessionID string) ([]interaction.HistoryItem, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return nil, err
	}
	return record.session.History()
}

func (app *App) Inspect(sessionID, runID string) (host.Receipt, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return host.Receipt{}, err
	}
	return record.session.Inspect(runID)
}

func (app *App) PendingApprovals(sessionID string) ([]host.PendingApproval, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return nil, err
	}
	return record.session.PendingApprovals()
}

func (app *App) AnswerApproval(sessionID, approvalID string, allow bool) error {
	record, err := app.session(sessionID)
	if err != nil {
		return err
	}
	return record.session.AnswerApproval(approvalID, allow)
}

func (app *App) Stop(sessionID, runID string) error {
	record, err := app.session(sessionID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(runID) == "" {
		record.operation.Lock()
		defer record.operation.Unlock()
		if record.cancel != nil {
			record.cancel()
		}
		return nil
	}
	return record.session.Stop(app.context(), runID)
}

func (app *App) Cancel(sessionID, runID, reason string) (host.Receipt, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return host.Receipt{}, err
	}
	return record.session.Cancel(app.context(), runID, reason)
}

func (app *App) ApplyDelivery(sessionID string, request DeliveryRequest) (host.Receipt, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return host.Receipt{}, err
	}
	return record.session.ApplyDelivery(app.context(), request.RunID, request.DeliveryID)
}

func (app *App) ExportBackups(sessionID, runID, deliveryID, parent string) (string, error) {
	record, err := app.session(sessionID)
	if err != nil {
		return "", err
	}
	return record.session.ExportBackups(runID, deliveryID, parent)
}

func (app *App) Models(workspace string) ([]ModelView, error) {
	root, err := cleanWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	cfg, err := desktopConfig(root)
	if err != nil {
		return nil, err
	}
	models := make([]ModelView, 0)
	for _, entry := range cfg.Providers {
		for _, name := range entry.ChatModelList() {
			ref := entry.Name + "/" + name
			models = append(models, ModelView{Ref: ref, Label: ref, Default: ref == cfg.DefaultModel || entry.Name == cfg.DefaultModel})
		}
	}
	return models, nil
}

func (app *App) withEvents(record *sessionRecord, action func(context.Context) (host.Receipt, error)) (host.Receipt, error) {
	record.action.Lock()
	defer record.action.Unlock()
	ctx, cancel := context.WithCancel(app.context())
	record.operation.Lock()
	record.cancel = cancel
	record.operation.Unlock()
	defer func() {
		record.operation.Lock()
		record.cancel = nil
		cancel()
		record.operation.Unlock()
	}()
	events, unsubscribe, err := record.session.Subscribe(ctx, record.cursor)
	if err != nil {
		return host.Receipt{}, err
	}
	defer unsubscribe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for event := range events {
			if event.Sequence > record.cursor {
				record.cursor = event.Sequence
			}
			app.emit("aip:event", event)
		}
	}()
	receipt, actionErr := action(ctx)
	cancel()
	<-done
	app.emit("aip:receipt", receipt)
	return receipt, actionErr
}

func (app *App) session(sessionID string) (*sessionRecord, error) {
	app.mu.RLock()
	record := app.sessions[strings.TrimSpace(sessionID)]
	app.mu.RUnlock()
	if record == nil {
		return nil, fmt.Errorf("AIP session %q is unavailable", sessionID)
	}
	return record, nil
}

func (app *App) context() context.Context {
	if app.ctx != nil {
		return app.ctx
	}
	return context.Background()
}

func sessionView(id string, record *sessionRecord) SessionView {
	return SessionView{
		SessionID: id, ConversationID: record.session.ConversationID(), Workspace: record.session.Workspace(),
		Model: record.request.Model, Authority: record.request.Authority, Network: record.request.Network,
		WorkspaceOptions: record.request.WorkspaceOptions,
	}
}

func cleanWorkspace(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workspace must be a directory")
	}
	return filepath.Clean(absolute), nil
}

func desktopConfig(workspace string) (*config.Config, error) {
	if workspace == "" {
		return config.LoadUserConfigReadOnly()
	}
	return config.LoadForRootReadOnly(workspace)
}

func composeProductSession(stateRoot, candidateRoot string) sessionFactory {
	return func(ctx context.Context, request SessionRequest) (sessionAPI, error) {
		cfg, err := desktopConfig(request.Workspace)
		if err != nil {
			return nil, fmt.Errorf("load model configuration: %w", err)
		}
		selection := provider.Selection{Ref: strings.TrimSpace(request.Model)}
		if effort := strings.TrimSpace(request.Effort); effort != "" {
			selection.Effort = &effort
		}
		turnHost, err := aipapp.Compose(ctx, aipapp.Options{
			Models:               &model.Options{Config: cfg, Interaction: selection, Execution: selection},
			VerifyBeforeDelivery: request.VerifyBeforeDelivery,
			StateRoot:            stateRoot, CandidateRoot: candidateRoot,
		})
		if err != nil {
			return nil, fmt.Errorf("compose AIP runtime: %w", err)
		}
		authoritySelection, err := productAuthority(request)
		if err != nil {
			return nil, err
		}
		return product.NewSession(product.SessionOptions{
			Host: turnHost, ConversationID: strings.TrimSpace(request.ConversationID), Workspace: request.Workspace,
			Authority: authoritySelection,
		})
	}
}

func productAuthority(request SessionRequest) (authority.Selection, error) {
	selection := authority.Selection{
		Profile: authority.Profile(strings.TrimSpace(request.Authority)), Network: request.Network,
		AccessRoots: append([]string(nil), request.AccessRoots...),
		Options:     request.WorkspaceOptions,
	}
	if _, err := authority.CompileSelection(selection, request.Workspace, nil); err != nil {
		return authority.Selection{}, err
	}
	return selection, nil
}
