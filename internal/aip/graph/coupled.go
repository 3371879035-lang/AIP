package graph

// L3OutcomePublication is the only execution feedback that leaves the worker
// lane. It intentionally contains observed results and artifact references,
// never the Builder transcript or hidden overlay source.
type L3OutcomePublication struct {
	TaskHash           string                  `json:"task_hash"`
	RevisionHash       string                  `json:"revision_hash"`
	Attempt            int                     `json:"attempt"`
	MethodSummary      string                  `json:"method_summary,omitempty"`
	PatchHash          string                  `json:"patch_hash,omitempty"`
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

// PublicCommandEvidence contains only the mechanical status of a public
// command. Command text and output remain inside the Harness evidence store.
type PublicCommandEvidence struct {
	ID         string `json:"id"`
	ExitCode   int    `json:"exit_code"`
	TimedOut   bool   `json:"timed_out"`
	DurationMS int64  `json:"duration_ms"`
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

func ValidArbitrationDecision(value string) bool {
	switch value {
	case "retry_l3", "replan_l2", "research", "ask_user", "meta_critic", "stop", "continue_checker":
		return true
	default:
		return false
	}
}
