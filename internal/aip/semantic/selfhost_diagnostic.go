package semantic

import (
	"errors"

	"reasonix/internal/aip/contract"
)

type AlphaRenameDiagnostic struct {
	Version               string `json:"version"`
	DevelopmentEvidence   bool   `json:"development_evidence"`
	ExternalEvidence      bool   `json:"external_evidence"`
	LegacyBeforeSHA256    string `json:"legacy_before_sha256"`
	LegacyRenamedSHA256   string `json:"legacy_renamed_sha256"`
	SemanticBeforeSHA256  string `json:"semantic_before_sha256"`
	SemanticRenamedSHA256 string `json:"semantic_renamed_sha256"`
	GraphBeforeSHA256     string `json:"graph_before_sha256"`
	GraphRenamedSHA256    string `json:"graph_renamed_sha256"`
	AuditBeforeSHA256     string `json:"audit_before_sha256"`
	AuditRenamedSHA256    string `json:"audit_renamed_sha256"`
	DefectReproduced      bool   `json:"defect_reproduced"`
	FixVerified           bool   `json:"fix_verified"`
}

// DiagnoseAlphaRename compares the pre-v1.3 ID-sensitive representation with
// the canonical alpha-invariant compiler. It is self-hosted development
// evidence and must never be reported as external generalization evidence.
func DiagnoseAlphaRename(
	beforeRequirement RequirementRevision,
	beforeAcceptance AcceptanceRevision,
	renamedRequirement RequirementRevision,
	renamedAcceptance AcceptanceRevision,
	implementation Implementation,
) (AlphaRenameDiagnostic, error) {
	before, err := Compile(beforeRequirement, beforeAcceptance, implementation)
	if err != nil {
		return AlphaRenameDiagnostic{}, err
	}
	renamed, err := Compile(renamedRequirement, renamedAcceptance, implementation)
	if err != nil {
		return AlphaRenameDiagnostic{}, err
	}
	legacyBefore, err := contract.SHA256(Normalize(Program{
		Requirement: beforeRequirement, Acceptance: beforeAcceptance, Implementation: implementation,
	}))
	if err != nil {
		return AlphaRenameDiagnostic{}, err
	}
	legacyRenamed, err := contract.SHA256(Normalize(Program{
		Requirement: renamedRequirement, Acceptance: renamedAcceptance, Implementation: implementation,
	}))
	if err != nil {
		return AlphaRenameDiagnostic{}, err
	}
	record := AlphaRenameDiagnostic{
		Version: "aip.selfhost-alpha-rename/v1", DevelopmentEvidence: true, ExternalEvidence: false,
		LegacyBeforeSHA256: legacyBefore, LegacyRenamedSHA256: legacyRenamed,
		SemanticBeforeSHA256: before.SemanticSHA256, SemanticRenamedSHA256: renamed.SemanticSHA256,
		GraphBeforeSHA256: before.GraphSHA256, GraphRenamedSHA256: renamed.GraphSHA256,
		AuditBeforeSHA256: before.AuditSHA256, AuditRenamedSHA256: renamed.AuditSHA256,
	}
	record.DefectReproduced = record.LegacyBeforeSHA256 != record.LegacyRenamedSHA256
	record.FixVerified = record.SemanticBeforeSHA256 == record.SemanticRenamedSHA256 &&
		record.GraphBeforeSHA256 == record.GraphRenamedSHA256 &&
		record.AuditBeforeSHA256 != record.AuditRenamedSHA256
	if !record.DefectReproduced || !record.FixVerified {
		return record, errors.New("alpha-rename self-host diagnostic did not reproduce the old defect and verify the canonical fix")
	}
	return record, nil
}
