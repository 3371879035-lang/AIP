package graph

import (
	"fmt"
	"strings"
)

// L3OutcomePublication is the only execution feedback that leaves the worker
// lane. It intentionally contains observed results and artifact references,
// never the Builder transcript or hidden overlay source.
type L3OutcomePublication struct {
	TaskHash           string                  `json:"task_hash"`
	RevisionHash       string                  `json:"revision_hash"`
	Attempt            int                     `json:"attempt"`
	MethodSummary      string                  `json:"method_summary,omitempty"`
	PatchHash          string                  `json:"patch_hash,omitempty"`
	CanonicalDiff      string                  `json:"canonical_diff,omitempty"`
	DiffTruncated      bool                    `json:"diff_truncated,omitempty"`
	ProjectPaths       []string                `json:"project_paths,omitempty"`
	ChangedPaths       []string                `json:"changed_paths,omitempty"`
	ScopeValid         bool                    `json:"scope_valid"`
	ScopeFindings      []string                `json:"scope_findings,omitempty"`
	Commands           []PublicCommandEvidence `json:"commands,omitempty"`
	CheckerVerdict     string                  `json:"checker_verdict,omitempty"`
	TechnicalPass      bool                    `json:"technical_pass"`
	FailureFingerprint string                  `json:"failure_fingerprint,omitempty"`
	StopReason         string                  `json:"stop_reason,omitempty"`
	Findings           []string                `json:"findings,omitempty"`
	EvidenceIDs        []string                `json:"evidence_ids"`
}

// PublicCommandEvidence contains the mechanical status of a public command and
// an optional bounded, credential-redacted failure diagnostic. Command text,
// full output and hidden-test evidence remain inside the Harness store.
type PublicCommandEvidence struct {
	ID         string `json:"id"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	DurationMS int64  `json:"duration_ms"`
	Diagnostic string `json:"diagnostic,omitempty"`
}

type L2CriticRecord struct {
	PublicationHash string   `json:"publication_hash"`
	Targets         []string `json:"targets"`
	Findings        []string `json:"findings"`
	Alternatives    []string `json:"alternatives,omitempty"`
	Recommendation  string   `json:"recommendation"`
	EvidenceIDs     []string `json:"evidence_ids"`
}

type L1ArbitrationRecord struct {
	PublicationHash string   `json:"publication_hash"`
	CriticHash      string   `json:"critic_hash"`
	Decision        string   `json:"decision"`
	Reason          string   `json:"reason"`
	EvidenceIDs     []string `json:"evidence_ids"`
	Context         string   `json:"context,omitempty"`
}

type ClaimStatus string

const (
	ClaimVerified ClaimStatus = "verified"
	ClaimPartial  ClaimStatus = "partial"
	ClaimUnknown  ClaimStatus = "unknown"
	ClaimFailed   ClaimStatus = "failed"
)

type DeliveryClaim struct {
	Statement   string      `json:"statement"`
	Status      ClaimStatus `json:"status"`
	EvidenceIDs []string    `json:"evidence_ids"`
}

// L1DeliveryReport is an evidence-bound explanation for a person. It never
// owns the ready state: DeliverGate still checks Harness and Checker.
type L1DeliveryReport struct {
	Claims      []DeliveryClaim `json:"claims"`
	Risks       []string        `json:"risks,omitempty"`
	Rollback    string          `json:"rollback,omitempty"`
	EvidenceIDs []string        `json:"evidence_ids"`
}

// ClaimEvidence is the host-owned minimum evidence available to the final L1
// explanation. It intentionally describes evidence categories rather than
// exposing hidden tests, command output, or private role transcripts.
type ClaimEvidence struct {
	ID               string
	Kind             string
	SupportsVerified bool
}

// ValidateClaimSet makes delivery language subordinate to mechanical facts.
// A verified claim must cite both the Harness and Checker evidence that were
// actually observed for this execution. Partial, unknown and failed claims may
// be useful explanations, but cannot smuggle an unavailable evidence ID.
func ValidateClaimSet(report L1DeliveryReport, evidence []ClaimEvidence) error {
	allowed := map[string]ClaimEvidence{}
	for _, item := range evidence {
		if strings.TrimSpace(item.ID) != "" {
			allowed[item.ID] = item
		}
	}
	validateIDs := func(ids []string) error {
		for _, id := range ids {
			if _, ok := allowed[id]; !ok {
				return fmt.Errorf("delivery claim referenced unavailable evidence %q", id)
			}
		}
		return nil
	}
	if err := validateIDs(report.EvidenceIDs); err != nil {
		return err
	}
	for _, claim := range report.Claims {
		if strings.TrimSpace(claim.Statement) == "" {
			return fmt.Errorf("delivery claim has no statement")
		}
		switch claim.Status {
		case ClaimVerified, ClaimPartial, ClaimUnknown, ClaimFailed:
		default:
			return fmt.Errorf("delivery claim %q has invalid status %q", claim.Statement, claim.Status)
		}
		if err := validateIDs(claim.EvidenceIDs); err != nil {
			return err
		}
		if claim.Status != ClaimVerified {
			continue
		}
		seenHarness, seenChecker := false, false
		for _, id := range claim.EvidenceIDs {
			item := allowed[id]
			if !item.SupportsVerified {
				return fmt.Errorf("verified delivery claim %q cites non-verifying evidence %q", claim.Statement, id)
			}
			seenHarness = seenHarness || item.Kind == "harness"
			seenChecker = seenChecker || item.Kind == "checker"
		}
		if !seenHarness || !seenChecker {
			return fmt.Errorf("verified delivery claim %q requires harness and checker evidence", claim.Statement)
		}
	}
	return nil
}

// DowngradeUncorroboratedVerifiedClaims keeps a delivery explanation honest
// when a model labels a single-source observation as verified. The host never
// invents evidence or upgrades a claim: it only changes verified to partial
// when the configured two-source delivery contract is not met.
func DowngradeUncorroboratedVerifiedClaims(report L1DeliveryReport, evidence []ClaimEvidence) (L1DeliveryReport, []string) {
	allowed := map[string]ClaimEvidence{}
	for _, item := range evidence {
		if strings.TrimSpace(item.ID) != "" {
			allowed[item.ID] = item
		}
	}
	downgraded := make([]string, 0)
	for index := range report.Claims {
		claim := &report.Claims[index]
		if claim.Status != ClaimVerified {
			continue
		}
		seenHarness, seenChecker := false, false
		for _, id := range claim.EvidenceIDs {
			item, ok := allowed[id]
			if !ok || !item.SupportsVerified {
				continue
			}
			seenHarness = seenHarness || item.Kind == "harness"
			seenChecker = seenChecker || item.Kind == "checker"
		}
		if seenHarness && seenChecker {
			continue
		}
		claim.Status = ClaimPartial
		downgraded = append(downgraded, claim.Statement)
	}
	return report, downgraded
}

func ValidArbitrationDecision(value string) bool {
	switch value {
	case "retry_l3", "replan_l2", "research", "ask_user", "meta_critic", "stop", "continue_checker":
		return true
	default:
		return false
	}
}
