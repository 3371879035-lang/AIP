package native

import (
	"testing"

	"reasonix/internal/aip/contract"
)

func TestAssessComplexityRoutesWithoutCriticForSimple(t *testing.T) {
	got := AssessComplexity(1, 1, 0, 0, false)
	if got.Level != contract.ComplexitySimple || !got.Locked {
		t.Fatalf("simple assessment = %+v", got)
	}
}

func TestAssessComplexityRaisesForUncertaintyAndBreadth(t *testing.T) {
	if got := AssessComplexity(2, 2, 1, 1, false); got.Level != contract.ComplexityStandard {
		t.Fatalf("standard assessment = %+v", got)
	}
	if got := AssessComplexity(4, 9, 3, 1, true); got.Level != contract.ComplexityComplex {
		t.Fatalf("complex assessment = %+v", got)
	}
}

func TestAssessComplexityDoesNotTreatFineGrainedSingleFileRequirementsAsComplex(t *testing.T) {
	got := AssessComplexity(9, 1, 0, 0, false)
	if got.Level != contract.ComplexityStandard {
		t.Fatalf("one-file acceptance detail should remain standard, got %+v", got)
	}
}
