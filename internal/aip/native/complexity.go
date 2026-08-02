package native

import (
	"fmt"

	"reasonix/internal/aip/contract"
)

// AssessComplexity is deterministic routing policy. A model may only raise
// the result later; it cannot bypass the mechanical signals here.
func AssessComplexity(requirements int, writePaths int, createPaths int, unknowns int, crossModule bool) contract.ComplexityAssessment {
	level := contract.ComplexitySimple
	reasons := []string{}
	if requirements > 1 || createPaths > 0 || crossModule || unknowns > 0 {
		level = contract.ComplexityStandard
		reasons = append(reasons, "multiple requirements or unresolved execution context")
	}
	if writePaths > 8 || createPaths > 2 || crossModule && (requirements > 3 || unknowns > 0) {
		level = contract.ComplexityComplex
		reasons = append(reasons, "broad scope or cross-module uncertainty")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "single requirement with precise existing scope")
	}
	return contract.NormalizeComplexityAssessment(contract.ComplexityAssessment{
		Version: contract.SemanticVersion, Level: level, Reasons: reasons,
		Signals: []string{fmt.Sprintf("requirements=%d", requirements), fmt.Sprintf("write_paths=%d", writePaths)}, Locked: true,
	})
}
