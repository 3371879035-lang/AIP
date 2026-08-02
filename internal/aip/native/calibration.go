package native

import (
	"path/filepath"
	"strings"

	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/forecast"
	aipruntime "reasonix/internal/aip/runtime"
)

type deliveryOutcome struct {
	Decision            contract.DeliveryDecision `json:"decision"`
	UserAcceptanceKnown bool                      `json:"user_acceptance_known"`
	UserAccepted        bool                      `json:"user_accepted"`
}

func (c *Coordinator) recordCapability(store *aipruntime.SessionStore, result aipruntime.ExecutionResult, programHash, capabilityKey string, proposal contract.ScopeProposal, complexity contract.ComplexityAssessment, delivery deliveryOutcome) {
	record := c.buildCapabilityRecord(result, programHash, capabilityKey, proposal, complexity, delivery)
	_, _ = store.WriteJSON("capability-record.json", record)
	if record.EvidenceClass != "real" {
		return
	}
	home := strings.TrimSpace(c.SessionDir)
	if home == "" {
		home = filepath.Dir(store.Dir)
	}
	path := filepath.Join(home, "aip", "capability-records.jsonl")
	if err := forecast.Append(path, record); err != nil {
		_, _ = store.WriteJSON("capability-record-error.json", struct {
			Error string `json:"error"`
		}{Error: err.Error()})
		return
	}
	if records, err := forecast.Read(path); err == nil {
		_, _ = store.WriteJSON("empirical-capability.json", forecast.Summarize(forecast.ComparableRecords(records, record), false))
	}
}

func (c *Coordinator) buildCapabilityRecord(result aipruntime.ExecutionResult, programHash, capabilityKey string, proposal contract.ScopeProposal, complexity contract.ComplexityAssessment, delivery deliveryOutcome) contract.CapabilityRecord {
	worker := strings.TrimSpace(c.WorkerKind)
	if worker == "" {
		worker = "reasonix"
	}
	evidenceClass := "real"
	syntheticProvider := strings.TrimSpace(c.SyntheticProvider)
	if syntheticProvider != "" {
		evidenceClass = "synthetic"
		worker = "mock"
	}
	record := contract.CapabilityRecord{
		Version: contract.Version, CapabilityKey: strings.TrimSpace(capabilityKey), EvidenceClass: evidenceClass, SyntheticProvider: syntheticProvider,
		Protocol: "aip-core-v1", Worker: worker, Checker: strings.TrimSpace(c.Model),
		Language: inferLanguage(proposal.WritePaths, proposal.CreatePaths), TaskType: string(complexity.Level),
		ScopeRisk: string(proposal.Risk), TestCondition: strings.Join(proposal.CommandIDs, ","),
		TechnicalVerified: result.Receipt.HarnessVerified, UserAcceptanceKnown: delivery.UserAcceptanceKnown,
		UserAccepted: delivery.UserAccepted, ScopeViolation: strings.Contains(result.StopReason, "scope"),
		FalseVerification: result.State == contract.StateReady && !result.Receipt.HarnessVerified,
		Attempts:          len(result.Attempts), StopReason: result.StopReason, RunSHA256: programHash,
	}
	return record
}

func inferLanguage(groups ...[]string) string {
	for _, paths := range groups {
		for _, path := range paths {
			switch strings.ToLower(filepath.Ext(path)) {
			case ".go":
				return "go"
			case ".py":
				return "python"
			case ".ts", ".tsx":
				return "typescript"
			case ".js", ".mjs", ".jsx":
				return "javascript"
			}
		}
	}
	return "unknown"
}
