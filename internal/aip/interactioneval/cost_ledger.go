package interactioneval

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const costLedgerVersion = "aip.professional-eval-cost/v1"

var (
	ErrEvaluationBudgetExceeded   = errors.New("evaluation budget exceeded")
	ErrEvaluationCostMissing      = errors.New("evaluation cost is missing")
	ErrEvaluationCurrencyMismatch = errors.New("evaluation currency mismatch")
)

type CostLedgerEntry struct {
	TrialID   string  `json:"trial_id"`
	Kind      string  `json:"kind"`
	Amount    float64 `json:"amount"`
	CreatedAt string  `json:"created_at"`
}

type CostLedger struct {
	Version    string             `json:"version"`
	Currency   string             `json:"currency"`
	HardCap    float64            `json:"hard_cap"`
	Spent      float64            `json:"spent"`
	Reserved   float64            `json:"reserved"`
	Active     map[string]float64 `json:"active,omitempty"`
	Entries    []CostLedgerEntry  `json:"entries"`
	StopReason string             `json:"stop_reason,omitempty"`
}

type CostLedgerStore struct {
	mu   sync.Mutex
	path string
	data CostLedger
}

func OpenCostLedger(path string, hardCap float64) (*CostLedgerStore, error) {
	path = strings.TrimSpace(path)
	if path == "" || hardCap <= 0 || hardCap > 10 {
		return nil, errors.New("cost ledger path and hard cap in (0, 10] are required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	store := &CostLedgerStore{path: abs}
	data, err := os.ReadFile(abs)
	if errors.Is(err, os.ErrNotExist) {
		store.data = CostLedger{
			Version: costLedgerVersion, Currency: "CNY", HardCap: money(hardCap), Active: map[string]float64{},
		}
		if err := store.persistLocked(); err != nil {
			return nil, err
		}
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &store.data); err != nil {
		return nil, fmt.Errorf("decode cost ledger: %w", err)
	}
	if store.data.Version != costLedgerVersion || store.data.Currency != "CNY" {
		return nil, errors.New("unsupported cost ledger")
	}
	if money(store.data.HardCap) != money(hardCap) {
		return nil, errors.New("cost ledger hard cap cannot change across batches")
	}
	if store.data.Active == nil {
		store.data.Active = map[string]float64{}
	}
	return store, nil
}

func (s *CostLedgerStore) Reserve(trialID string, amount float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	trialID = strings.TrimSpace(trialID)
	amount = money(amount)
	if trialID == "" || amount <= 0 {
		return errors.New("trial id and positive reservation are required")
	}
	if _, exists := s.data.Active[trialID]; exists {
		return fmt.Errorf("trial %q already has a budget reservation", trialID)
	}
	if money(s.data.Spent+s.data.Reserved+amount) > s.data.HardCap {
		s.data.StopReason = "global-budget-reservation-exceeded"
		_ = s.persistLocked()
		return ErrEvaluationBudgetExceeded
	}
	s.data.Active[trialID] = amount
	s.data.Reserved = money(s.data.Reserved + amount)
	s.data.Entries = append(s.data.Entries, CostLedgerEntry{TrialID: trialID, Kind: "reserve", Amount: amount, CreatedAt: nowUTC()})
	return s.persistLocked()
}

func (s *CostLedgerStore) Reconcile(trialID string, actual float64, currency string, measured bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	trialID = strings.TrimSpace(trialID)
	reserved, exists := s.data.Active[trialID]
	if !exists {
		return fmt.Errorf("trial %q has no active budget reservation", trialID)
	}
	actual = money(actual)
	if canonicalCurrency(currency) != "CNY" {
		s.data.StopReason = "trial-currency-mismatch"
		_ = s.persistLocked()
		return ErrEvaluationCurrencyMismatch
	}
	if !measured || actual < 0 {
		s.data.StopReason = "trial-cost-missing"
		_ = s.persistLocked()
		return ErrEvaluationCostMissing
	}
	delete(s.data.Active, trialID)
	s.data.Reserved = money(s.data.Reserved - reserved)
	s.data.Spent = money(s.data.Spent + actual)
	s.data.Entries = append(s.data.Entries, CostLedgerEntry{TrialID: trialID, Kind: "reconcile", Amount: actual, CreatedAt: nowUTC()})
	if actual > reserved || money(s.data.Spent+s.data.Reserved) > s.data.HardCap {
		s.data.StopReason = "global-budget-overrun"
		if err := s.persistLocked(); err != nil {
			return err
		}
		return ErrEvaluationBudgetExceeded
	}
	return s.persistLocked()
}

func canonicalCurrency(value string) string {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "CNY", "RMB", "¥", "￥":
		return "CNY"
	case "USD", "$", "US$":
		return "USD"
	default:
		return strings.ToUpper(strings.TrimSpace(value))
	}
}

func (s *CostLedgerStore) Snapshot() CostLedger {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := s.data
	result.Active = make(map[string]float64, len(s.data.Active))
	for key, value := range s.data.Active {
		result.Active[key] = value
	}
	result.Entries = append([]CostLedgerEntry(nil), s.data.Entries...)
	return result
}

func (s *CostLedgerStore) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	return writeJSONAtomic(s.path, s.data)
}

func money(value float64) float64 {
	return math.Round(value*1_000_000) / 1_000_000
}
