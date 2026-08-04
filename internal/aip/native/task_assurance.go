package native

import (
	"reasonix/internal/aip/contract"
	"reasonix/internal/aip/graph"
	aipruntime "reasonix/internal/aip/runtime"
)

// assessTaskVector converts currently observable task facts into the minimum
// assurance level. Unknown dimensions remain zero rather than turning model
// confidence into a claim of low risk.
func assessTaskVector(draft contract.IntentDraft, proposal contract.ScopeProposal, commands []aipruntime.CommandSpec) graph.TaskVector {
	writeCount := len(proposal.WritePaths) + len(proposal.CreatePaths)
	return graph.TaskVector{
		Ambiguity:            countRisk(len(draft.Unknowns)),
		Scope:                scopeRisk(writeCount),
		VerificationGap:      verificationRisk(len(commands)),
		Novelty:              createPathRisk(len(proposal.CreatePaths)),
		ExecutionInstability: crossFileRisk(writeCount),
	}
}

func countRisk(count int) int {
	switch {
	case count <= 0:
		return 0
	case count == 1:
		return 1
	case count == 2:
		return 2
	default:
		return 3
	}
}

func scopeRisk(count int) int {
	switch {
	case count <= 1:
		return 0
	case count <= 3:
		return 1
	case count <= 8:
		return 2
	default:
		return 3
	}
}

func verificationRisk(commandCount int) int {
	if commandCount == 0 {
		return 3
	}
	return 0
}

func createPathRisk(count int) int {
	if count == 0 {
		return 0
	}
	return 1
}

func crossFileRisk(count int) int {
	if count > 3 {
		return 2
	}
	if count > 1 {
		return 1
	}
	return 0
}
