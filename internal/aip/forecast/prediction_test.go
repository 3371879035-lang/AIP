package forecast

import "testing"

func TestPredictionNeverBecomesEvidence(t *testing.T) {
	predictions := []Prediction{{CapabilityKey: "pure-function", Model: "flash", Probability: 0.9, Basis: "model estimate", RecordedBeforeRun: true}}
	calibration, err := Calibrate(predictions, []bool{false})
	if err != nil {
		t.Fatal(err)
	}
	if calibration.Informative || calibration.BrierScore <= 0 || calibration.MeanAbsError <= 0 {
		t.Fatalf("unexpected calibration: %+v", calibration)
	}
}

func TestPredictionMustBePreRunAndBounded(t *testing.T) {
	if err := ValidatePrediction(Prediction{CapabilityKey: "x", Model: "m", Probability: 1.2, RecordedBeforeRun: true}); err == nil {
		t.Fatal("out-of-range prediction accepted")
	}
	if err := ValidatePrediction(Prediction{CapabilityKey: "x", Model: "m", Probability: 0.5}); err == nil {
		t.Fatal("post-run-ambiguous prediction accepted")
	}
}

func TestIntervalPredictionIsComparedWithoutBecomingEvidence(t *testing.T) {
	prediction := IntervalPrediction{CapabilityKey: "repository-change", Model: "flash", Low: 0.6, High: 0.8, Basis: []string{"similar task"}, Assumptions: []string{"tests available"}, RecordedBeforeRun: true}
	comparison, err := CompareInterval(prediction, true)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Outcome != 1 || comparison.Midpoint != 0.7 || comparison.BrierScore <= 0 || comparison.EmpiricalEvidence {
		t.Fatalf("comparison = %+v", comparison)
	}
}
