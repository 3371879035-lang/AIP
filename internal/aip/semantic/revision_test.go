package semantic

import "testing"

func frozenRevisionInput() (RequirementRevision, AcceptanceRevision) {
	r := RequirementRevision{ID: "req-1", Version: 1, Source: SourceRecord{RawRequest: "behavior"}, Requirements: []Requirement{{ID: "behavior", Description: "behavior"}}}
	a := AcceptanceRevision{ID: "acc-1", RequirementRevisionID: r.ID, Cases: []BehaviorCase{{ID: "positive", RequirementIDs: []string{"behavior"}, Kind: "positive", Given: "input", When: "call", Then: "output"}}, Assertions: []Acceptance{{ID: "assert", RequirementIDs: []string{"behavior"}, BehaviorIDs: []string{"positive"}, Mode: "command", Description: "behavior holds", Expected: "output"}}}
	return r, a
}

func TestFreezeRevisionProducesStableHash(t *testing.T) {
	r, a := frozenRevisionInput()
	left, err := Freeze(r, a)
	if err != nil {
		t.Fatal(err)
	}
	right, err := Freeze(r, a)
	if err != nil {
		t.Fatal(err)
	}
	if left.SHA256 == "" || left.SHA256 != right.SHA256 || left.Requirement.Status != Frozen {
		t.Fatalf("unstable freeze: %+v %+v", left, right)
	}
}

func TestReviseCreatesNewFrozenRevisionAndPreservesParent(t *testing.T) {
	r, a := frozenRevisionInput()
	previous, err := Freeze(r, a)
	if err != nil {
		t.Fatal(err)
	}
	nextReq, nextAcc := frozenRevisionInput()
	nextReq.ID = "req-2"
	nextAcc.ID = "acc-2"
	old, next, err := Revise(previous, nextReq, nextAcc, "clarified boundary")
	if err != nil {
		t.Fatal(err)
	}
	if old.Requirement.Status != Revised || next.Requirement.ParentID != previous.Requirement.ID || next.Requirement.Status != Frozen {
		t.Fatalf("bad revision chain: %+v %+v", old, next)
	}
}

func TestBuildSpecDeltaRecordsRequirementChangeAndInvalidatesExecution(t *testing.T) {
	requirement, acceptance := frozenRevisionInput()
	previous, err := Freeze(requirement, acceptance)
	if err != nil {
		t.Fatal(err)
	}
	requirement.ID = "req-2"
	requirement.Requirements[0].Description = "changed visible behavior"
	acceptance.ID = "acc-2"
	_, next, err := Revise(previous, requirement, acceptance, "user changed the result")
	if err != nil {
		t.Fatal(err)
	}
	delta, err := BuildSpecDelta(previous, next, "user changed the result", "user")
	if err != nil {
		t.Fatal(err)
	}
	if !delta.InvalidatesExecution || !delta.RequiresUserConfirmation || len(delta.Changes) != 1 {
		t.Fatalf("unexpected delta: %#v", delta)
	}
	if delta.Changes[0].Kind != SpecModified || delta.Changes[0].RequirementID != "behavior" {
		t.Fatalf("requirement modification was not recorded: %#v", delta.Changes)
	}
}

func TestBuildSpecDeltaAllowsMechanicalAcceptanceRevisionButStillInvalidatesGraph(t *testing.T) {
	requirement, acceptance := frozenRevisionInput()
	previous, err := Freeze(requirement, acceptance)
	if err != nil {
		t.Fatal(err)
	}
	requirement.ID = "req-2"
	acceptance.ID = "acc-2"
	acceptance.Cases = append(acceptance.Cases, BehaviorCase{ID: "boundary", RequirementIDs: []string{"behavior"}, Kind: "boundary", Given: "empty", When: "call", Then: "empty"})
	acceptance.Assertions[0].BehaviorIDs = append(acceptance.Assertions[0].BehaviorIDs, "boundary")
	_, next, err := Revise(previous, requirement, acceptance, "derived boundary")
	if err != nil {
		t.Fatal(err)
	}
	delta, err := BuildSpecDelta(previous, next, "derived boundary", "mechanical")
	if err != nil {
		t.Fatal(err)
	}
	if !delta.InvalidatesExecution || delta.RequiresUserConfirmation || !delta.AcceptanceChanged {
		t.Fatalf("unexpected mechanical delta: %#v", delta)
	}
}

func TestCompiledSpecDeltaDoesNotInvalidateForAlphaRename(t *testing.T) {
	r, a, implementation := validInput()
	first, err := Compile(r, a, implementation)
	if err != nil {
		t.Fatal(err)
	}
	left, err := FreezeCompiled(first)
	if err != nil {
		t.Fatal(err)
	}
	r.ID = "requirements-renamed"
	r.Requirements[0].ID = "requirement-renamed"
	a.ID = "acceptance-renamed"
	a.RequirementRevisionID = r.ID
	for index := range a.Cases {
		a.Cases[index].ID = "case-" + a.Cases[index].Kind
		a.Cases[index].RequirementIDs = []string{r.Requirements[0].ID}
	}
	a.Assertions[0].ID = "assertion-renamed"
	a.Assertions[0].RequirementIDs = []string{r.Requirements[0].ID}
	a.Assertions[0].BehaviorIDs = []string{a.Cases[0].ID, a.Cases[1].ID}
	second, err := Compile(r, a, implementation)
	if err != nil {
		t.Fatal(err)
	}
	right, err := FreezeCompiled(second)
	if err != nil {
		t.Fatal(err)
	}
	delta, err := BuildCompiledSpecDelta(left, right, "renamed internal references", "mechanical")
	if err != nil {
		t.Fatal(err)
	}
	if delta.SemanticChanged || delta.GraphChanged || delta.InvalidatesExecution || !delta.AuditChanged {
		t.Fatalf("alpha rename invalidated execution: %#v", delta)
	}
}
