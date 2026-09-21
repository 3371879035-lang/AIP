package outcome

import (
	"fmt"
	"strings"
)

// RepairScope records what kind of response the observed failure facts justify.
// It is evidence for AIP governance, not authority to perform the response.
type RepairScope string

const (
	RepairNoChange   RepairScope = "no-change"
	RepairLocal      RepairScope = "local"
	RepairStructural RepairScope = "structural"
	RepairNonCode    RepairScope = "non-code"
	RepairSemantic   RepairScope = "semantic"
	RepairUnknown    RepairScope = "unknown"
)

type PatchMetrics struct {
	AddedLines       int `json:"added_lines"`
	DeletedLines     int `json:"deleted_lines"`
	ChangedFiles     int `json:"changed_files"`
	NewFiles         int `json:"new_files"`
	SameFailureCount int `json:"same_failure_count"`
}

type RepairDiagnosis struct {
	Scope              RepairScope  `json:"scope"`
	Explanation        string       `json:"explanation"`
	NextStep           string       `json:"next_step"`
	FailureFingerprint string       `json:"failure_fingerprint"`
	AttemptIDs         []string     `json:"attempt_ids"`
	Metrics            PatchMetrics `json:"patch_metrics"`
	EvidenceIDs        []string     `json:"evidence_ids"`
}

func (d RepairDiagnosis) Validate() error {
	switch d.Scope {
	case RepairNoChange, RepairLocal, RepairStructural, RepairNonCode, RepairSemantic, RepairUnknown:
	default:
		return fmt.Errorf("invalid Repair scope %q", d.Scope)
	}
	if strings.TrimSpace(d.Explanation) == "" || strings.TrimSpace(d.NextStep) == "" ||
		strings.TrimSpace(d.FailureFingerprint) == "" || len(d.AttemptIDs) < 1 || len(d.AttemptIDs) > 2 ||
		len(d.EvidenceIDs) == 0 || d.Metrics.SameFailureCount < 2 ||
		d.Metrics.AddedLines < 0 || d.Metrics.DeletedLines < 0 || d.Metrics.ChangedFiles < 0 || d.Metrics.NewFiles < 0 {
		return fmt.Errorf("incomplete Repair diagnosis")
	}
	for _, id := range append(append([]string(nil), d.AttemptIDs...), d.EvidenceIDs...) {
		if !validID(id) {
			return fmt.Errorf("invalid Repair diagnosis link")
		}
	}
	if len(d.AttemptIDs) == 2 && d.AttemptIDs[0] == d.AttemptIDs[1] {
		return fmt.Errorf("Repair diagnosis requires two distinct Attempts")
	}
	return nil
}

func cloneRepairDiagnosis(d RepairDiagnosis) RepairDiagnosis {
	copy := d
	copy.AttemptIDs = append([]string(nil), d.AttemptIDs...)
	copy.EvidenceIDs = append([]string(nil), d.EvidenceIDs...)
	return copy
}
