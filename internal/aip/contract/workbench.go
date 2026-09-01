package contract

// AIPWorkbenchView is the deliberately small, read-only projection rendered
// in the desktop overview for a native AIP run. It is not a second runtime
// state model: every field comes from an already-persisted public artifact.
//
// The type intentionally excludes paths outside the project, hidden
// acceptance, environment values, credentials, role transcripts, and private
// reasoning. Keep it presentation-oriented so callers cannot mistake it for
// an execution or authority API.
type AIPWorkbenchView struct {
	Available     bool                      `json:"available"`
	Status        AIPWorkbenchStatus        `json:"status"`
	Understanding AIPWorkbenchUnderstanding `json:"understanding"`
	Task          AIPWorkbenchTask          `json:"task"`
	Boundary      AIPWorkbenchBoundary      `json:"boundary"`
	Acceptance    []AIPWorkbenchAcceptance  `json:"acceptance"`
	Plan          *AIPWorkbenchPlan         `json:"plan,omitempty"`
	Evidence      []AIPWorkbenchEvidence    `json:"evidence"`
	Delivery      AIPWorkbenchDelivery      `json:"delivery"`
}

type AIPWorkbenchStatus struct {
	RunID             string `json:"runId,omitempty"`
	RunState          string `json:"runState,omitempty"`
	DeliveryState     string `json:"deliveryState,omitempty"`
	VerificationState string `json:"verificationState,omitempty"`
	State             string `json:"state,omitempty"`
	Stage             string `json:"stage,omitempty"`
	StopReason        string `json:"stopReason,omitempty"`
	NeedsInput        bool   `json:"needsInput,omitempty"`
	ResumeRequired    bool   `json:"resumeRequired,omitempty"`
	Attempt           int    `json:"attempt,omitempty"`
	ModelCalls        int    `json:"modelCalls,omitempty"`
	MaxCalls          int    `json:"maxCalls,omitempty"`
	Cost              Money  `json:"cost"`
	CostKnown         bool   `json:"costKnown,omitempty"`
}

type AIPWorkbenchUnderstanding struct {
	Available            bool     `json:"available"`
	Interpretation       string   `json:"interpretation,omitempty"`
	Goal                 string   `json:"goal,omitempty"`
	ConfirmationRequired bool     `json:"confirmationRequired,omitempty"`
	ConfirmationStatus   string   `json:"confirmationStatus,omitempty"`
	Questions            []string `json:"questions"`
}

type AIPWorkbenchTask struct {
	Available bool     `json:"available"`
	Goal      string   `json:"goal,omitempty"`
	Outcomes  []string `json:"outcomes"`
	NonGoals  []string `json:"nonGoals"`
}

// AIPWorkbenchBoundary uses counts rather than filesystem roots. The user can
// see the applicable permission and risk boundary without exposing absolute
// host paths or turning the Overview into a file browser.
type AIPWorkbenchBoundary struct {
	Available   bool     `json:"available"`
	ReadRoots   int      `json:"readRoots,omitempty"`
	WriteRoots  int      `json:"writeRoots,omitempty"`
	CreateRoots int      `json:"createRoots,omitempty"`
	Permissions []string `json:"permissions"`
	RiskBounds  []string `json:"riskBounds"`
}

type AIPWorkbenchAcceptance struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Expected    string `json:"expected,omitempty"`
	Kind        string `json:"kind,omitempty"`
}

type AIPWorkbenchPlan struct {
	Summary string   `json:"summary,omitempty"`
	Steps   []string `json:"steps"`
}

type AIPWorkbenchEvidence struct {
	ID       string `json:"id"`
	Category string `json:"category"`
	Summary  string `json:"summary,omitempty"`
	Status   string `json:"status,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
	TimedOut bool   `json:"timedOut,omitempty"`
	Output   string `json:"output,omitempty"`
}

type AIPWorkbenchDelivery struct {
	Available bool     `json:"available"`
	Summary   string   `json:"summary,omitempty"`
	Completed []string `json:"completed"`
	Partial   []string `json:"partial"`
	Failed    []string `json:"failed"`
	Unknown   []string `json:"unknown"`
	Risks     []string `json:"risks"`
	Rollback  string   `json:"rollback,omitempty"`
	Evidence  []string `json:"evidence"`
}
