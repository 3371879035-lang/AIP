package forecast

import (
	"path/filepath"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestSummarySuppressesPercentagesBelowTenSamples(t *testing.T) {
	records := make([]contract.CapabilityRecord, 9)
	for i := range records {
		records[i] = contract.CapabilityRecord{TechnicalVerified: true, Attempts: 1}
	}
	s := Summarize(records, false)
	if s.Level != LevelExperimental || s.FirstAttemptWilson95 != nil || s.WithinTwoAttemptsWilson95 != nil {
		t.Fatalf("summary leaked premature statistics: %+v", s)
	}
}

func TestSummaryShowsWilsonAfterTenComparableRecords(t *testing.T) {
	records := make([]contract.CapabilityRecord, 10)
	for i := range records {
		records[i] = contract.CapabilityRecord{TechnicalVerified: true, UserAccepted: i < 8, Attempts: 1}
	}
	s := Summarize(records, false)
	if s.Level != LevelProven || s.FirstAttemptWilson95 == nil || s.WithinTwoAttemptsWilson95 == nil {
		t.Fatalf("summary did not expose evidence-backed interval: %+v", s)
	}
	if s.FirstAttemptWilson95.Low <= 0 || s.FirstAttemptWilson95.High > 1 {
		t.Fatalf("invalid Wilson interval: %+v", s.FirstAttemptWilson95)
	}
}

func TestAppendReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "records.jsonl")
	record := contract.CapabilityRecord{Worker: "flash", TaskType: "bug-fix", TechnicalVerified: true, Attempts: 2}
	if err := Append(path, record); err != nil {
		t.Fatal(err)
	}
	records, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Version != contract.Version || records[0].Worker != "flash" {
		t.Fatalf("round trip = %+v", records)
	}
}

func TestUserAcceptanceStatisticsExcludeUnknownOutcomes(t *testing.T) {
	records := make([]contract.CapabilityRecord, 12)
	for i := range records {
		records[i].TechnicalVerified = true
		records[i].Attempts = 1
		if i < 10 {
			records[i].UserAcceptanceKnown = true
			records[i].UserAccepted = i < 8
		}
	}
	summary := Summarize(records, false)
	if summary.UserAcceptanceSamples != 10 || summary.UserAccepted != 8 || summary.UserAcceptedWilson95 == nil {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestComparableRecordsDoNotMixWorkersLanguagesOrTaskTypes(t *testing.T) {
	target := contract.CapabilityRecord{
		CapabilityKey: "python-bug-fix", Protocol: "aip-core-v1", Worker: "reasonix",
		Checker: "deepseek-v4-flash", Language: "python", TaskType: "standard",
		ScopeRisk: "low", TestCondition: "pytest",
	}
	records := []contract.CapabilityRecord{
		target,
		func() contract.CapabilityRecord { value := target; value.Worker = "aider"; return value }(),
		func() contract.CapabilityRecord { value := target; value.Language = "go"; return value }(),
		func() contract.CapabilityRecord { value := target; value.TaskType = "complex"; return value }(),
	}

	comparable := ComparableRecords(records, target)
	if len(comparable) != 1 || comparable[0].Worker != "reasonix" {
		t.Fatalf("comparable records = %+v", comparable)
	}
}
