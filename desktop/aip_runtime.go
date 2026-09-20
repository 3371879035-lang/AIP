package main

import (
	"context"
	"fmt"
	"strings"

	aipapp "reasonix/internal/aip/app"
	"reasonix/internal/aip/authority"
	"reasonix/internal/aip/model"
	"reasonix/internal/aip/product"
	"reasonix/internal/config"
	"reasonix/internal/event"
	"reasonix/internal/permission"
	"reasonix/internal/provider"
)

func composeDesktopAIPSession(
	ctx context.Context,
	cfg *config.Config,
	workspace string,
	conversationID string,
	modelRef string,
	effort *string,
	toolApprovalMode string,
	sink event.Sink,
) (*desktopAIPSession, error) {
	if cfg == nil {
		return nil, fmt.Errorf("desktop model configuration is required")
	}
	layoutRoot, err := product.DefaultHome()
	if err != nil {
		return nil, err
	}
	layout, err := product.ResolveLayout(layoutRoot)
	if err != nil {
		return nil, err
	}
	selection := provider.Selection{Ref: strings.TrimSpace(modelRef), Effort: cloneStringPtr(effort)}
	turnHost, err := aipapp.Compose(ctx, aipapp.Options{
		Models: &model.Options{
			Config: cfg, Interaction: selection, Execution: selection,
		},
		ExecutionPlugins: append([]config.PluginEntry(nil), cfg.Plugins...),
		StateRoot:        layout.StateRoot,
		CandidateRoot:    layout.CandidateRoot,
	})
	if err != nil {
		return nil, fmt.Errorf("compose AIP product runtime: %w", err)
	}
	productSession, err := product.NewSession(product.SessionOptions{
		Host: turnHost, ConversationID: conversationID, Workspace: workspace,
		Authority: desktopAuthoritySelection(toolApprovalMode, workspace),
	})
	if err != nil {
		return nil, err
	}
	return newDesktopAIPSession(productSession, sink), nil
}

func desktopAuthoritySelection(toolApprovalMode, workspace string) authority.Selection {
	switch normalizeToolApprovalMode(toolApprovalMode) {
	case controlToolApprovalAuto:
		return authority.Selection{Profile: authority.Auto, Network: true}
	case controlToolApprovalYolo:
		return authority.Selection{Profile: authority.FullAccess, Network: true}
	default:
		policy := permission.New("ask", nil, nil, nil).WithAllowDynamicBashFallback(true)
		scope := authority.Scope{
			ToolPolicy: &policy,
			Capabilities: []authority.Capability{
				authority.ReadLocal, authority.DiscloseToModel, authority.SendToNetwork,
				authority.WriteOrDelete, authority.UseCredential, authority.ExternalEffect,
				authority.ExecuteLocalProcess, authority.UnconfinedHostProcess,
			},
		}
		if strings.TrimSpace(workspace) != "" {
			scope.WriteRoots = []string{workspace}
		}
		return authority.Selection{Profile: authority.Custom, Custom: &scope}
	}
}

const (
	controlToolApprovalAuto = "auto"
	controlToolApprovalYolo = "yolo"
)
