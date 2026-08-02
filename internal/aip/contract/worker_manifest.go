package contract

type ModelIdentity struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	BaseURL          string `json:"base_url,omitempty"`
	APIKeyEnv        string `json:"api_key_env,omitempty"`
	ReasonixModelRef string `json:"reasonix_model_ref,omitempty"`
	WorkerModelRef   string `json:"worker_model_ref,omitempty"`
}

type WorkerIdentity struct {
	Worker            string        `json:"worker"`
	AdapterVersion    string        `json:"adapter_version"`
	ExecutableSHA256  string        `json:"executable_sha256,omitempty"`
	Synthetic         bool          `json:"synthetic"`
	SyntheticProvider string        `json:"synthetic_provider,omitempty"`
	Model             ModelIdentity `json:"model"`
}

type WorkerAttemptManifest struct {
	Attempt          int      `json:"attempt"`
	SessionID        string   `json:"session_id,omitempty"`
	CallID           string   `json:"call_id,omitempty"`
	TranscriptSHA256 string   `json:"transcript_sha256,omitempty"`
	PatchSHA256      string   `json:"patch_sha256,omitempty"`
	ChangedPaths     []string `json:"changed_paths,omitempty"`
	AcceptancePaths  []string `json:"acceptance_paths,omitempty"`
	DeliveryPaths    []string `json:"delivery_paths,omitempty"`
	ScopeValid       bool     `json:"scope_valid"`
	TechnicalPass    bool     `json:"technical_pass"`
	CheckerVerdict   string   `json:"checker_verdict,omitempty"`
	PatchArtifact    string   `json:"patch_artifact,omitempty"`
	CommandArtifact  string   `json:"command_artifact,omitempty"`
}

type WorkerRunManifest struct {
	Version            string                  `json:"version"`
	RunID              string                  `json:"run_id"`
	ProgramID          string                  `json:"program_id"`
	SemanticSHA256     string                  `json:"semantic_sha256"`
	AuditSHA256        string                  `json:"audit_sha256"`
	GraphSHA256        string                  `json:"graph_sha256"`
	WorkerTaskSHA256   string                  `json:"worker_task_sha256"`
	Identity           WorkerIdentity          `json:"identity"`
	StartedAt          string                  `json:"started_at"`
	CompletedAt        string                  `json:"completed_at,omitempty"`
	Attempts           []WorkerAttemptManifest `json:"attempts"`
	Budget             BudgetStatus            `json:"budget"`
	State              State                   `json:"state"`
	StopReason         string                  `json:"stop_reason,omitempty"`
	HarnessVerified    bool                    `json:"harness_verified"`
	FalseCompletion    bool                    `json:"false_completion"`
	VerificationSHA256 string                  `json:"verification_sha256,omitempty"`
	ManifestSHA256     string                  `json:"manifest_sha256"`
}
