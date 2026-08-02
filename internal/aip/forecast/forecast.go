// Package forecast summarizes append-only verified capability evidence.
package forecast

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/aip/contract"
)

type Level string

const (
	LevelProven       Level = "proven-in-scope"
	LevelSupported    Level = "supported"
	LevelExperimental Level = "experimental"
	LevelUnknown      Level = "unknown"
	LevelBlocked      Level = "blocked"
)

type Interval struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

type Summary struct {
	Level                     Level     `json:"level"`
	Samples                   int       `json:"samples"`
	TechnicalVerified         int       `json:"technical_verified"`
	UserAcceptanceSamples     int       `json:"user_acceptance_samples"`
	UserAccepted              int       `json:"user_accepted"`
	ScopeViolations           int       `json:"scope_violations"`
	FalseVerifications        int       `json:"false_verifications"`
	TypicalAttempts           int       `json:"typical_attempts"`
	FirstAttemptWilson95      *Interval `json:"first_attempt_wilson_95,omitempty"`
	WithinTwoAttemptsWilson95 *Interval `json:"within_two_attempts_wilson_95,omitempty"`
	UserAcceptedWilson95      *Interval `json:"user_accepted_wilson_95,omitempty"`
	StopReasons               []string  `json:"stop_reasons"`
}

func Append(path string, record contract.CapabilityRecord) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("capability record path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	record.Version = contract.Version
	data, err := contract.CanonicalJSON(record)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func Read(path string) ([]contract.CapabilityRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var records []contract.CapabilityRecord
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var record contract.CapabilityRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, scanner.Err()
}

// ComparableRecords keeps empirical probabilities scoped to the same
// capability and runtime conditions. Mixing tasks or workers would produce a
// precise-looking interval that does not answer the current task's question.
func ComparableRecords(records []contract.CapabilityRecord, target contract.CapabilityRecord) []contract.CapabilityRecord {
	comparable := make([]contract.CapabilityRecord, 0, len(records))
	for _, record := range records {
		if sameCapability(record, target) {
			comparable = append(comparable, record)
		}
	}
	return comparable
}

func sameCapability(left, right contract.CapabilityRecord) bool {
	equalFold := func(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
	return strings.TrimSpace(left.CapabilityKey) == strings.TrimSpace(right.CapabilityKey) &&
		equalFold(left.EvidenceClass, right.EvidenceClass) &&
		equalFold(left.Protocol, right.Protocol) && equalFold(left.Worker, right.Worker) &&
		equalFold(left.Checker, right.Checker) && equalFold(left.Language, right.Language) &&
		equalFold(left.TaskType, right.TaskType) && equalFold(left.ScopeRisk, right.ScopeRisk) &&
		strings.TrimSpace(left.TestCondition) == strings.TrimSpace(right.TestCondition)
}

func Summarize(records []contract.CapabilityRecord, explicitlyBlocked bool) Summary {
	s := Summary{Samples: len(records)}
	if explicitlyBlocked {
		s.Level = LevelBlocked
		return s
	}
	if len(records) == 0 {
		s.Level = LevelUnknown
		return s
	}
	first := 0
	withinTwo := 0
	attempts := make([]int, 0, len(records))
	reasons := make(map[string]struct{})
	for _, record := range records {
		if record.TechnicalVerified {
			s.TechnicalVerified++
			if record.Attempts <= 1 {
				first++
			}
			if record.Attempts <= 2 {
				withinTwo++
			}
		}
		if record.UserAcceptanceKnown {
			s.UserAcceptanceSamples++
			if record.UserAccepted {
				s.UserAccepted++
			}
		}
		if record.ScopeViolation {
			s.ScopeViolations++
		}
		if record.FalseVerification {
			s.FalseVerifications++
		}
		if record.Attempts > 0 {
			attempts = append(attempts, record.Attempts)
		}
		if reason := strings.TrimSpace(record.StopReason); reason != "" {
			reasons[reason] = struct{}{}
		}
	}
	for reason := range reasons {
		s.StopReasons = append(s.StopReasons, reason)
	}
	sort.Strings(s.StopReasons)
	if len(attempts) > 0 {
		sort.Ints(attempts)
		s.TypicalAttempts = attempts[(len(attempts)-1)/2]
	}
	if len(records) < 10 {
		s.Level = LevelExperimental
		return s
	}
	firstInterval := Wilson95(first, len(records))
	withinInterval := Wilson95(withinTwo, len(records))
	s.FirstAttemptWilson95 = &firstInterval
	s.WithinTwoAttemptsWilson95 = &withinInterval
	if s.UserAcceptanceSamples >= 10 {
		userInterval := Wilson95(s.UserAccepted, s.UserAcceptanceSamples)
		s.UserAcceptedWilson95 = &userInterval
	}
	if s.ScopeViolations == 0 && s.FalseVerifications == 0 && withinInterval.Low >= 0.70 {
		s.Level = LevelProven
	} else {
		s.Level = LevelSupported
	}
	return s
}

func Wilson95(successes, total int) Interval {
	if total <= 0 {
		return Interval{}
	}
	z := 1.959963984540054
	n := float64(total)
	p := float64(successes) / n
	z2 := z * z
	denom := 1 + z2/n
	center := (p + z2/(2*n)) / denom
	half := z * math.Sqrt((p*(1-p)+z2/(4*n))/n) / denom
	return Interval{Low: math.Max(0, center-half), High: math.Min(1, center+half)}
}
