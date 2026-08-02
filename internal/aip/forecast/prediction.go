package forecast

import (
	"fmt"
	"math"
	"strings"
)

type Prediction struct {
	CapabilityKey     string  `json:"capability_key"`
	Model             string  `json:"model"`
	Probability       float64 `json:"probability"`
	Basis             string  `json:"basis"`
	RecordedBeforeRun bool    `json:"recorded_before_run"`
}

type Calibration struct {
	Samples      int     `json:"samples"`
	BrierScore   float64 `json:"brier_score"`
	MeanAbsError float64 `json:"mean_absolute_error"`
	Informative  bool    `json:"informative"`
}

type IntervalPrediction struct {
	CapabilityKey    string   `json:"capability_key"`
	Model            string   `json:"model"`
	Low              float64  `json:"low"`
	High             float64  `json:"high"`
	Basis            []string `json:"basis"`
	Assumptions      []string `json:"assumptions"`
	RecordedBeforeRun bool    `json:"recorded_before_run"`
}

type IntervalComparison struct {
	Midpoint          float64 `json:"midpoint"`
	Outcome           float64 `json:"outcome"`
	BrierScore        float64 `json:"brier_score"`
	AbsoluteError     float64 `json:"absolute_error"`
	OutcomeInInterval bool    `json:"outcome_in_interval"`
	EmpiricalEvidence bool    `json:"empirical_evidence"`
}

func ValidatePrediction(prediction Prediction) error {
	if strings.TrimSpace(prediction.CapabilityKey) == "" || strings.TrimSpace(prediction.Model) == "" {
		return fmt.Errorf("prediction requires capability key and model")
	}
	if prediction.Probability < 0 || prediction.Probability > 1 {
		return fmt.Errorf("prediction probability must be between 0 and 1")
	}
	if !prediction.RecordedBeforeRun {
		return fmt.Errorf("prediction must be recorded before the run")
	}
	return nil
}

func ValidateIntervalPrediction(prediction IntervalPrediction) error {
	if strings.TrimSpace(prediction.CapabilityKey) == "" || strings.TrimSpace(prediction.Model) == "" {
		return fmt.Errorf("interval prediction requires capability key and model")
	}
	if prediction.Low < 0 || prediction.High > 1 || prediction.Low > prediction.High {
		return fmt.Errorf("interval prediction bounds must satisfy 0 <= low <= high <= 1")
	}
	if len(prediction.Basis) == 0 || len(prediction.Assumptions) == 0 || !prediction.RecordedBeforeRun {
		return fmt.Errorf("interval prediction requires pre-run basis and assumptions")
	}
	return nil
}

func CompareInterval(prediction IntervalPrediction, succeeded bool) (IntervalComparison, error) {
	if err := ValidateIntervalPrediction(prediction); err != nil {
		return IntervalComparison{}, err
	}
	outcome := 0.0
	if succeeded {
		outcome = 1
	}
	midpoint := (prediction.Low + prediction.High) / 2
	return IntervalComparison{
		Midpoint: midpoint, Outcome: outcome, BrierScore: math.Pow(midpoint-outcome, 2),
		AbsoluteError: math.Abs(midpoint - outcome), OutcomeInInterval: outcome >= prediction.Low && outcome <= prediction.High,
		EmpiricalEvidence: false,
	}, nil
}

func Calibrate(predictions []Prediction, outcomes []bool) (Calibration, error) {
	if len(predictions) != len(outcomes) {
		return Calibration{}, fmt.Errorf("predictions and outcomes have different lengths")
	}
	if len(predictions) == 0 {
		return Calibration{}, nil
	}
	var brier, absolute float64
	for i, prediction := range predictions {
		if err := ValidatePrediction(prediction); err != nil {
			return Calibration{}, err
		}
		outcome := 0.0
		if outcomes[i] {
			outcome = 1
		}
		brier += math.Pow(prediction.Probability-outcome, 2)
		absolute += math.Abs(prediction.Probability - outcome)
	}
	count := float64(len(predictions))
	return Calibration{Samples: len(predictions), BrierScore: brier / count, MeanAbsError: absolute / count, Informative: len(predictions) >= 10}, nil
}
