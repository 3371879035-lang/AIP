package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/host"
	"reasonix/internal/aip/work"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

type command struct {
	ID               string         `json:"id"`
	Action           string         `json:"action"`
	ConversationID   string         `json:"conversation_id,omitempty"`
	RequestID        string         `json:"request_id,omitempty"`
	UserInput        string         `json:"user_input,omitempty"`
	InReplyToTurnID  string         `json:"in_reply_to_turn_id,omitempty"`
	UnderstandingID  string         `json:"understanding_id,omitempty"`
	Workspace        string         `json:"workspace,omitempty"`
	Inputs           []commandInput `json:"inputs,omitempty"`
	AuthorityProfile string         `json:"authority_profile,omitempty"`
	CustomAuthority  *commandScope  `json:"custom_authority,omitempty"`
	Network          bool           `json:"network,omitempty"`
	AccessRoots      []string       `json:"access_roots,omitempty"`
	RunID            string         `json:"run_id,omitempty"`
	DeliveryID       string         `json:"delivery_id,omitempty"`
	ApprovalID       string         `json:"approval_id,omitempty"`
	Allow            bool           `json:"allow,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	After            uint64         `json:"after,omitempty"`
}

type commandScope struct {
	ToolMode        string                 `json:"tool_mode,omitempty"`
	Capabilities    []authority.Capability `json:"capabilities,omitempty"`
	ReadRoots       []string               `json:"read_roots,omitempty"`
	ReadFiles       []string               `json:"read_files,omitempty"`
	DisclosureRoots []string               `json:"disclosure_roots,omitempty"`
	DisclosureFiles []string               `json:"disclosure_files,omitempty"`
	WriteRoots      []string               `json:"write_roots,omitempty"`
}

type commandInput struct {
	Path        string `json:"path"`
	DisplayName string `json:"display_name,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
}

type envelope struct {
	Type   string `json:"type"`
	ID     string `json:"id,omitempty"`
	Action string `json:"action,omitempty"`
	OK     bool   `json:"ok,omitempty"`
	Data   any    `json:"data,omitempty"`
	Error  string `json:"error,omitempty"`
}

type output struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func modelSelection(ref string) provider.Selection {
	return provider.Selection{Ref: strings.TrimSpace(ref)}
}

func serveNDJSON(ctx context.Context, turnHost *host.TurnHost, input io.Reader, writer io.Writer) error {
	if turnHost == nil {
		return fmt.Errorf("AIP TurnHost is required")
	}
	streamCtx, cancelStreams := context.WithCancel(ctx)
	defer cancelStreams()
	out := &output{encoder: json.NewEncoder(writer)}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var workGroup sync.WaitGroup
	for scanner.Scan() {
		item, err := decodeCommand(scanner.Bytes())
		if err != nil {
			out.write(envelope{Type: "response", Error: err.Error()})
			continue
		}
		if item.Action == "subscribe" {
			if err := subscribe(streamCtx, turnHost, item, out); err != nil {
				out.failure(item, err)
			} else {
				out.success(item, map[string]any{"conversation_id": item.ConversationID, "after": item.After})
			}
			continue
		}
		workGroup.Add(1)
		go func(item command) {
			defer workGroup.Done()
			data, err := dispatch(ctx, turnHost, item)
			if err != nil {
				out.failure(item, err)
				return
			}
			out.success(item, data)
		}(item)
	}
	if err := scanner.Err(); err != nil {
		cancelStreams()
		workGroup.Wait()
		return err
	}
	cancelStreams()
	workGroup.Wait()
	return nil
}

func decodeCommand(data []byte) (command, error) {
	var item command
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&item); err != nil {
		return command{}, fmt.Errorf("invalid command: %w", err)
	}
	if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Action) == "" {
		return command{}, fmt.Errorf("command id and action are required")
	}
	return item, nil
}

func dispatch(ctx context.Context, turnHost *host.TurnHost, item command) (any, error) {
	switch item.Action {
	case "create_conversation":
		id, err := productID("conversation")
		if err != nil {
			return nil, err
		}
		return map[string]string{"conversation_id": id}, nil
	case "open_conversation":
		if strings.TrimSpace(item.ConversationID) == "" {
			return nil, fmt.Errorf("conversation_id is required")
		}
		return map[string]string{"conversation_id": item.ConversationID}, nil
	case "turn", "confirm":
		request, err := item.turnRequest()
		if err != nil {
			return nil, err
		}
		return turnHost.HandleTurn(ctx, request)
	case "continue", "verify":
		if strings.TrimSpace(item.RunID) == "" || strings.TrimSpace(item.ConversationID) == "" {
			return nil, fmt.Errorf("conversation_id and run_id are required")
		}
		return turnHost.HandleTurn(ctx, host.TurnRequest{
			ConversationID: item.ConversationID, RequestID: item.RequestID,
			ContinueRunID: item.RunID, VerificationOnly: item.Action == "verify",
		})
	case "approval":
		if err := turnHost.AnswerApproval(item.ConversationID, item.ApprovalID, item.Allow); err != nil {
			return nil, err
		}
		return map[string]any{"approval_id": item.ApprovalID, "allow": item.Allow}, nil
	case "approvals":
		return turnHost.PendingApprovals(item.ConversationID)
	case "stop":
		return nil, turnHost.StopExecution(ctx, item.ConversationID, item.RunID)
	case "cancel":
		return turnHost.CancelRun(ctx, item.ConversationID, item.RunID, item.Reason)
	case "status":
		return turnHost.InspectRun(item.ConversationID, item.RunID)
	case "apply_delivery":
		return turnHost.ApplyDelivery(ctx, item.ConversationID, item.RunID, item.DeliveryID)
	case "delivery_status":
		receipt, err := turnHost.InspectRun(item.ConversationID, item.RunID)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(item.DeliveryID) == "" {
			return nil, fmt.Errorf("delivery_id is required")
		}
		if receipt.DeliveryID != item.DeliveryID {
			return nil, fmt.Errorf("Delivery %q is not the current Delivery for Run %q", item.DeliveryID, item.RunID)
		}
		return receipt, nil
	case "candidate":
		receipt, err := turnHost.InspectRun(item.ConversationID, item.RunID)
		if err != nil {
			return nil, err
		}
		path := ""
		if receipt.View != nil {
			path = receipt.View.Candidate
		}
		return map[string]any{"run_id": item.RunID, "candidate": path, "delivery": receipt.Delivery}, nil
	case "history":
		return turnHost.ConversationHistory(item.ConversationID)
	default:
		return nil, fmt.Errorf("unknown action %q", item.Action)
	}
}

func (item command) turnRequest() (host.TurnRequest, error) {
	inputs := make([]work.InputSpec, 0, len(item.Inputs))
	for _, input := range item.Inputs {
		inputs = append(inputs, work.InputSpec{
			Path: input.Path, DisplayName: input.DisplayName, MediaType: input.MediaType,
		})
	}
	selection := authority.Selection{
		Profile: authorityProfile(item.AuthorityProfile), Network: item.Network,
		AccessRoots: append([]string(nil), item.AccessRoots...),
	}
	if item.CustomAuthority != nil {
		if profile := strings.TrimSpace(item.AuthorityProfile); profile != "" && profile != string(authority.Custom) {
			return host.TurnRequest{}, fmt.Errorf("custom_authority conflicts with authority_profile %q", profile)
		}
		if item.Network || len(item.AccessRoots) != 0 {
			return host.TurnRequest{}, fmt.Errorf("custom_authority must express network and path capabilities explicitly")
		}
		mode := strings.TrimSpace(item.CustomAuthority.ToolMode)
		if mode == "" {
			mode = "ask"
		}
		policy := permission.New(mode, nil, nil, nil).WithAllowDynamicBashFallback(true)
		selection = authority.Selection{Profile: authority.Custom, Custom: &authority.Scope{
			ToolPolicy: &policy, Capabilities: append([]authority.Capability(nil), item.CustomAuthority.Capabilities...),
			ReadRoots:       append([]string(nil), item.CustomAuthority.ReadRoots...),
			ReadFiles:       append([]string(nil), item.CustomAuthority.ReadFiles...),
			DisclosureRoots: append([]string(nil), item.CustomAuthority.DisclosureRoots...),
			DisclosureFiles: append([]string(nil), item.CustomAuthority.DisclosureFiles...),
			WriteRoots:      append([]string(nil), item.CustomAuthority.WriteRoots...),
		}}
	}
	return host.TurnRequest{
		ConversationID: item.ConversationID, RequestID: item.RequestID, UserInput: item.UserInput,
		InReplyToTurnID: item.InReplyToTurnID, ConfirmUnderstandingID: item.UnderstandingID,
		Workspace: item.Workspace, Inputs: inputs,
		Authority: selection,
	}, nil
}

func authorityProfile(value string) authority.Profile {
	switch strings.TrimSpace(value) {
	case "":
		return authority.Auto
	case string(authority.Protected):
		return authority.Protected
	case string(authority.Auto):
		return authority.Auto
	case string(authority.FullAccess):
		return authority.FullAccess
	default:
		return authority.Profile(value)
	}
}

func subscribe(ctx context.Context, turnHost *host.TurnHost, item command, out *output) error {
	if strings.TrimSpace(item.ConversationID) == "" {
		return fmt.Errorf("conversation_id is required")
	}
	events, cancel, err := turnHost.SubscribeEvents(ctx, item.ConversationID, item.After)
	if err != nil {
		return err
	}
	go func() {
		defer cancel()
		for event := range events {
			out.write(envelope{Type: "event", Data: event})
		}
	}()
	return nil
}

func (out *output) success(item command, data any) {
	out.write(envelope{Type: "response", ID: item.ID, Action: item.Action, OK: true, Data: data})
}

func (out *output) failure(item command, err error) {
	out.write(envelope{Type: "response", ID: item.ID, Action: item.Action, Error: err.Error()})
}

func (out *output) write(item envelope) {
	out.mu.Lock()
	defer out.mu.Unlock()
	_ = out.encoder.Encode(item)
}

func productID(kind string) (string, error) {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		return "", fmt.Errorf("create %s ID: %w", kind, err)
	}
	return kind + "-" + hex.EncodeToString(data[:]), nil
}
