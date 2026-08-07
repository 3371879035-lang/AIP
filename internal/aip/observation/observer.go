// Package observation verifies user-visible runtime behavior without giving
// an observer authority over requirements, source changes, or success state.
package observation

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/semantic"
)

const Version = "aip.observation/v1"

type Status string

const (
	StatusPassed       Status = "passed"
	StatusFailed       Status = "failed"
	StatusBlocked      Status = "blocked"
	StatusManualReview Status = "manual-review"
)

// StartSpec is resolved from a trusted project command. It is runtime input,
// never model-authored Program data.
type StartSpec struct {
	CommandID          string            `json:"command_id"`
	Executable         string            `json:"executable"`
	Args               []string          `json:"args,omitempty"`
	EvidencePaths      []string          `json:"evidence_paths,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	WorkingDirectory   string            `json:"working_directory,omitempty"`
	BaseURL            string            `json:"base_url,omitempty"`
	ReadyTimeoutMillis int               `json:"ready_timeout_millis,omitempty"`
}

type Request struct {
	WorkspaceRoot string                     `json:"workspace_root"`
	ArtifactsDir  string                     `json:"artifacts_dir"`
	Plan          semantic.ObservationPlan   `json:"plan"`
	Cases         []semantic.InteractionCase `json:"cases"`
	Start         StartSpec                  `json:"start"`
	ShowLive      bool                       `json:"show_live"`
}

type PreflightResult struct {
	Observer string   `json:"observer"`
	Version  string   `json:"version"`
	Ready    bool     `json:"ready"`
	Findings []string `json:"findings,omitempty"`
}

type Session struct {
	ID                  string                     `json:"id"`
	Target              semantic.InteractionTarget `json:"target"`
	ProcessID           int                        `json:"process_id,omitempty"`
	WindowHandle        uint64                     `json:"window_handle,omitempty"`
	BaseURL             string                     `json:"base_url,omitempty"`
	Observer            string                     `json:"observer"`
	ObserverVersion     string                     `json:"observer_version"`
	AutomationAvailable bool                       `json:"automation_available"`
}

type ActionReceipt struct {
	ActionID string `json:"action_id"`
	Kind     string `json:"kind"`
	Passed   bool   `json:"passed"`
	Actual   string `json:"actual,omitempty"`
	Error    string `json:"error,omitempty"`
}

type AssertionReceipt struct {
	AssertionID string `json:"assertion_id"`
	Kind        string `json:"kind"`
	Passed      bool   `json:"passed"`
	Actual      string `json:"actual,omitempty"`
	Expected    string `json:"expected,omitempty"`
	Error       string `json:"error,omitempty"`
}

type CaseReceipt struct {
	CaseID       string             `json:"case_id"`
	ProcessID    int                `json:"process_id,omitempty"`
	WindowHandle uint64             `json:"window_handle,omitempty"`
	Actions      []ActionReceipt    `json:"actions,omitempty"`
	Assertions   []AssertionReceipt `json:"assertions,omitempty"`
	Artifacts    []Artifact         `json:"artifacts,omitempty"`
	Console      string             `json:"console,omitempty"`
	Network      string             `json:"network,omitempty"`
	Passed       bool               `json:"passed"`
	ManualReview bool               `json:"manual_review"`
	StopReason   string             `json:"stop_reason,omitempty"`
}

type Artifact struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type Collection struct {
	Artifacts    []Artifact `json:"artifacts,omitempty"`
	Console      string     `json:"console,omitempty"`
	Network      string     `json:"network,omitempty"`
	ManualReason string     `json:"manual_reason,omitempty"`
	Findings     []string   `json:"findings,omitempty"`
}

type Receipt struct {
	Version         string                     `json:"version"`
	PlanID          string                     `json:"plan_id"`
	Target          semantic.InteractionTarget `json:"target"`
	StartCommandID  string                     `json:"start_command_id"`
	ProcessID       int                        `json:"process_id,omitempty"`
	WindowHandle    uint64                     `json:"window_handle,omitempty"`
	Observer        string                     `json:"observer,omitempty"`
	ObserverVersion string                     `json:"observer_version,omitempty"`
	Preflight       PreflightResult            `json:"preflight"`
	Cases           []CaseReceipt              `json:"cases,omitempty"`
	Artifacts       []Artifact                 `json:"artifacts,omitempty"`
	Console         string                     `json:"console,omitempty"`
	Network         string                     `json:"network,omitempty"`
	Passed          bool                       `json:"passed"`
	ManualReview    bool                       `json:"manual_review"`
	Status          Status                     `json:"status"`
	StopReason      string                     `json:"stop_reason,omitempty"`
	ReceiptSHA256   string                     `json:"receipt_sha256"`
}

type RuntimeObserver interface {
	Preflight(context.Context, Request) (PreflightResult, error)
	Start(context.Context, Request) (Session, error)
	Execute(context.Context, Session, semantic.InteractionCase) (CaseReceipt, error)
	Collect(context.Context, Session) (Collection, error)
	Stop(context.Context, Session) error
}

// ReferenceCapturer is an optional observer capability for producing a
// read-only accessibility reference before the Verifier authors UI checks.
type ReferenceCapturer interface {
	CaptureReference(context.Context, Request) ([]byte, error)
}

func ValidateRequest(request Request) error {
	if strings.TrimSpace(request.WorkspaceRoot) == "" || strings.TrimSpace(request.ArtifactsDir) == "" {
		return fmt.Errorf("observation workspace and artifact directory are required")
	}
	if request.Plan.ID == "" || request.Plan.StartCommandID == "" || request.Start.CommandID != request.Plan.StartCommandID {
		return fmt.Errorf("observation start command is not bound to the frozen plan")
	}
	if strings.TrimSpace(request.Start.Executable) == "" {
		return fmt.Errorf("trusted observation executable is required")
	}
	if request.Plan.Target == semantic.TargetWeb {
		if err := validateLoopbackURL(request.Start.BaseURL); err != nil {
			return err
		}
	}
	known := make(map[string]bool, len(request.Cases))
	for _, interaction := range request.Cases {
		if interaction.PlanID != request.Plan.ID {
			return fmt.Errorf("interaction case %q belongs to another plan", interaction.ID)
		}
		known[interaction.ID] = true
	}
	for _, id := range request.Plan.CaseIDs {
		if !known[id] {
			return fmt.Errorf("frozen interaction case %q is missing", id)
		}
	}
	return nil
}

func Run(ctx context.Context, observer RuntimeObserver, request Request) Receipt {
	receipt := Receipt{Version: Version, PlanID: request.Plan.ID, Target: request.Plan.Target, StartCommandID: request.Plan.StartCommandID, Status: StatusBlocked}
	if observer == nil || ValidateRequest(request) != nil {
		receipt.StopReason = "observer-request-invalid"
		return hashReceipt(receipt)
	}
	preflight, err := observer.Preflight(ctx, request)
	receipt.Preflight = preflight
	if err != nil || !preflight.Ready {
		receipt.StopReason = "observer-preflight-failed"
		return hashReceipt(receipt)
	}
	caseByID := make(map[string]semantic.InteractionCase, len(request.Cases))
	for _, interaction := range request.Cases {
		caseByID[interaction.ID] = interaction
	}
	failed := false
	sessionRecorded := false
	for index, id := range request.Plan.CaseIDs {
		caseRequest := request
		caseRequest.Cases = []semantic.InteractionCase{caseByID[id]}
		caseRequest.Plan.CaseIDs = []string{id}
		if len(request.Plan.CaseIDs) > 1 {
			caseRequest.ArtifactsDir = filepath.Join(request.ArtifactsDir, fmt.Sprintf("case-%02d-%s", index+1, safeArtifactName(id)))
		}
		session, startErr := observer.Start(ctx, caseRequest)
		if startErr != nil {
			receipt.Cases = append(receipt.Cases, CaseReceipt{CaseID: id, Passed: false, StopReason: "observer-start-failed"})
			failed = true
			receipt.StopReason = "observer-start-failed"
			break
		}
		if !sessionRecorded {
			receipt.ProcessID = session.ProcessID
			receipt.WindowHandle = session.WindowHandle
			receipt.Observer = session.Observer
			receipt.ObserverVersion = session.ObserverVersion
			sessionRecorded = true
		}
		caseReceipt, executeErr := observer.Execute(ctx, session, caseByID[id])
		caseReceipt.ProcessID = session.ProcessID
		caseReceipt.WindowHandle = session.WindowHandle
		if executeErr != nil {
			caseReceipt.CaseID = id
			caseReceipt.Passed = false
			caseReceipt.StopReason = "observer-execute-failed"
		}
		collection, collectErr := observer.Collect(ctx, session)
		if collectErr == nil {
			caseReceipt.Artifacts = append(caseReceipt.Artifacts, collection.Artifacts...)
			caseReceipt.Console = collection.Console
			caseReceipt.Network = collection.Network
			receipt.Artifacts = append(receipt.Artifacts, collection.Artifacts...)
			receipt.Console = appendCaseEvidence(receipt.Console, id, collection.Console)
			receipt.Network = appendCaseEvidence(receipt.Network, id, collection.Network)
			if collection.ManualReason != "" {
				caseReceipt.ManualReview = true
			}
			if len(collection.Findings) > 0 {
				caseReceipt.Passed = false
				caseReceipt.StopReason = "observation-security-finding"
			}
		} else {
			caseReceipt.Passed = false
			caseReceipt.StopReason = "observer-collect-failed"
		}
		if stopErr := observer.Stop(ctx, session); stopErr != nil {
			caseReceipt.Passed = false
			if caseReceipt.StopReason == "" {
				caseReceipt.StopReason = "observer-stop-failed"
			}
		}
		sort.Slice(caseReceipt.Artifacts, func(i, j int) bool {
			if caseReceipt.Artifacts[i].Kind == caseReceipt.Artifacts[j].Kind {
				return caseReceipt.Artifacts[i].Path < caseReceipt.Artifacts[j].Path
			}
			return caseReceipt.Artifacts[i].Kind < caseReceipt.Artifacts[j].Kind
		})
		receipt.Cases = append(receipt.Cases, caseReceipt)
		receipt.ManualReview = receipt.ManualReview || caseReceipt.ManualReview
		failed = failed || !caseReceipt.Passed
		if caseReceipt.StopReason == "observation-security-finding" || caseReceipt.StopReason == "observer-collect-failed" || caseReceipt.StopReason == "observer-stop-failed" {
			receipt.StopReason = caseReceipt.StopReason
		}
	}
	sort.Slice(receipt.Artifacts, func(i, j int) bool {
		if receipt.Artifacts[i].Kind == receipt.Artifacts[j].Kind {
			return receipt.Artifacts[i].Path < receipt.Artifacts[j].Path
		}
		return receipt.Artifacts[i].Kind < receipt.Artifacts[j].Kind
	})
	switch {
	case receipt.ManualReview:
		receipt.Status = StatusManualReview
		receipt.StopReason = "manual-observation-required"
	case failed:
		receipt.Status = StatusFailed
		if receipt.StopReason == "" {
			receipt.StopReason = "observation-failed"
		}
	default:
		receipt.Passed = true
		receipt.Status = StatusPassed
	}
	return hashReceipt(receipt)
}

func appendCaseEvidence(existing, caseID, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return existing
	}
	entry := "[" + caseID + "]\n" + value
	if strings.TrimSpace(existing) == "" {
		return entry
	}
	return existing + "\n" + entry
}

func validateLoopbackURL(raw string) error {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.Hostname() == "" {
		return fmt.Errorf("web observation requires a valid loopback URL")
	}
	host := strings.Trim(strings.ToLower(parsed.Hostname()), "[]")
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("web observation may only access loopback URLs")
		}
	}
	return nil
}

func hashReceipt(receipt Receipt) Receipt {
	copy := receipt
	copy.ReceiptSHA256 = ""
	receipt.ReceiptSHA256, _ = contract.SHA256(copy)
	return receipt
}
