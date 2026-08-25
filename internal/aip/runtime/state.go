package runtime

import (
	"fmt"

	"reasonix/internal/aip/contract"
)

var transitions = map[contract.State]map[contract.State]bool{
	contract.StateChat:             {contract.StateAligning: true},
	contract.StateAligning:         {contract.StateGuiding: true, contract.StateNeedsInput: true, contract.StateAwaitingScope: true, contract.StateNeedsHumanReview: true},
	contract.StateGuiding:          {contract.StateGuiding: true, contract.StateNeedsInput: true, contract.StateAwaitingScope: true, contract.StateRejected: true},
	contract.StateNeedsInput:       {contract.StateAligning: true, contract.StateRejected: true},
	contract.StateAwaitingScope:    {contract.StateCompiled: true, contract.StateNeedsInput: true, contract.StateRejected: true, contract.StateNeedsHumanReview: true},
	contract.StateCompiled:         {contract.StatePrecheck: true},
	contract.StatePrecheck:         {contract.StateExecuting: true, contract.StateNeedsInput: true, contract.StateNeedsHumanReview: true},
	contract.StateExecuting:        {contract.StateVerifying: true, contract.StateRepair: true, contract.StateNeedsHumanReview: true},
	contract.StateVerifying:        {contract.StatePostcheck: true, contract.StateRepair: true, contract.StateNeedsHumanReview: true},
	contract.StatePostcheck:        {contract.StateReady: true, contract.StateRepair: true, contract.StateNeedsHumanReview: true},
	contract.StateRepair:           {contract.StateExecuting: true, contract.StateNeedsHumanReview: true},
	contract.StateNeedsHumanReview: {contract.StateRejected: true, contract.StateReady: true},
	contract.StateReady:            {contract.StateAccepted: true, contract.StateRejected: true, contract.StateNeedsHumanReview: true},
	contract.StateAccepted:         {contract.StateRolledBack: true},
}

func CanTransition(from, to contract.State) bool {
	return transitions[from][to]
}

func Transition(from, to contract.State) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("invalid AIP state transition %q -> %q", from, to)
	}
	return nil
}
