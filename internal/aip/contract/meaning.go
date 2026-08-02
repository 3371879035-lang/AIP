package contract

import "strings"

type RequirementSemantics struct {
	Subject          string   `json:"subject,omitempty"`
	Trigger          string   `json:"trigger,omitempty"`
	Preconditions    []string `json:"preconditions,omitempty"`
	ObservableResult string   `json:"observable_result"`
	Constraints      []string `json:"constraints,omitempty"`
	FailureResult    string   `json:"failure_result,omitempty"`
}

func NormalizeRequirementSemantics(in RequirementSemantics) RequirementSemantics {
	in.Subject = strings.TrimSpace(in.Subject)
	in.Trigger = strings.TrimSpace(in.Trigger)
	in.Preconditions = NormalizeStrings(in.Preconditions)
	in.ObservableResult = strings.TrimSpace(in.ObservableResult)
	in.Constraints = NormalizeStrings(in.Constraints)
	in.FailureResult = strings.TrimSpace(in.FailureResult)
	return in
}

func (in RequirementSemantics) Empty() bool {
	in = NormalizeRequirementSemantics(in)
	return in.Subject == "" && in.Trigger == "" && len(in.Preconditions) == 0 &&
		in.ObservableResult == "" && len(in.Constraints) == 0 && in.FailureResult == ""
}
