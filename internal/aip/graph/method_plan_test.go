package graph

import (
	"strings"
	"testing"
)

func validMethodPlan(taskHash string) MethodPlan {
	return MethodPlan{
		Revision: 1, TaskHash: taskHash, Assurance: AssuranceA2, Reason: "inspect before implementing",
		WorkPackages: []WorkPackage{
			{ID: "inspect-api", Goal: "inspect the existing API", Responsibility: WorkResearch, ContextRefs: []string{"repository-index"}, ExpectedArtifacts: []string{"api-notes"}, VerificationRefs: []string{"frozen-task"}, ParallelGroup: "discovery"},
			{ID: "inspect-tests", Goal: "inspect existing tests", Responsibility: WorkL2, ContextRefs: []string{"acceptance-plan"}, ExpectedArtifacts: []string{"test-notes"}, VerificationRefs: []string{"acceptance-plan"}, ParallelGroup: "discovery"},
			{ID: "implement", Goal: "implement the frozen behavior", Dependencies: []string{"inspect-api", "inspect-tests"}, Responsibility: WorkL3, ContextRefs: []string{"frozen-task"}, WriteScopeRefs: []string{"scope-approval"}, ExpectedArtifacts: []string{"candidate-patch"}, VerificationRefs: []string{"acceptance-plan"}},
		},
	}
}

func TestCompileMethodPlanBuildsBoundedTaskSpecificGraph(t *testing.T) {
	instance, err := Compile(testTemplate(), testTask())
	if err != nil {
		t.Fatal(err)
	}
	plan := validMethodPlan(instance.FrozenTaskHash)
	// Research establishes intermediate evidence from the repository index; it
	// intentionally has no frozen acceptance result to cite yet.
	plan.WorkPackages[0].VerificationRefs = nil
	compiled, err := CompileMethodPlan(instance, plan, "inspect", "builder", DefaultMethodGraphPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if compiled.MethodPlanHash == "" || compiled.TemplateHash == instance.TemplateHash {
		t.Fatal("method plan did not change graph identity")
	}
	for _, id := range []string{"work-inspect-api", "work-inspect-tests"} {
		node, ok := templateNode(compiled.Template, id)
		if !ok || node.WorkPackageID == "" {
			t.Fatalf("missing compiled work node %q", id)
		}
	}
	if _, ok := templateNode(compiled.Template, "work-implement"); ok {
		t.Fatal("write work package became a second Builder attempt")
	}
	if node, _ := templateNode(compiled.Template, "builder"); node.Kind != NodeBuilder || node.Role != RoleBuilder || !strings.HasPrefix(node.WorkPackageID, "method-plan:") {
		t.Fatalf("Host Builder was not bound to the complete write plan: %#v", node)
	}
	if node, _ := templateNode(compiled.Template, "work-inspect-api"); node.ParallelKey != "method-discovery" || node.Kind != NodeResearch {
		t.Fatalf("invalid read-only package: %#v", node)
	}
}

func TestMethodPlanRejectsParallelOrUnserializedWrites(t *testing.T) {
	plan := validMethodPlan("task")
	plan.WorkPackages[2].ParallelGroup = "unsafe"
	if err := plan.Validate(DefaultMethodGraphPolicy()); err == nil || !strings.Contains(err.Error(), "cannot run in parallel") {
		t.Fatalf("parallel write accepted: %v", err)
	}
	plan = validMethodPlan("task")
	plan.WorkPackages = append(plan.WorkPackages, WorkPackage{ID: "second-write", Goal: "write again", Responsibility: WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"patch-2"}, VerificationRefs: []string{"acceptance"}})
	if err := plan.Validate(DefaultMethodGraphPolicy()); err == nil || !strings.Contains(err.Error(), "must depend") {
		t.Fatalf("unserialized writes accepted: %v", err)
	}
}

func TestMethodPlanAllowsReadOnlyEvidencePackageWithoutAcceptanceReference(t *testing.T) {
	plan := validMethodPlan("task")
	plan.WorkPackages[0].VerificationRefs = nil
	if err := plan.Validate(DefaultMethodGraphPolicy()); err != nil {
		t.Fatalf("read-only discovery backed by context was rejected: %v", err)
	}
}

func TestMethodPlanRejectsUnanchoredReadOnlyPackageAndUnverifiedWriter(t *testing.T) {
	plan := validMethodPlan("task")
	plan.WorkPackages[0].VerificationRefs = nil
	plan.WorkPackages[0].ContextRefs = nil
	plan.WorkPackages[0].ToolRequests = nil
	if err := plan.Validate(DefaultMethodGraphPolicy()); err == nil || !strings.Contains(err.Error(), "requires context or tool evidence") {
		t.Fatalf("unanchored read-only package was accepted: %v", err)
	}

	plan = validMethodPlan("task")
	plan.WorkPackages[2].VerificationRefs = nil
	if err := plan.Validate(DefaultMethodGraphPolicy()); err == nil || !strings.Contains(err.Error(), "L3 work package") {
		t.Fatalf("unverified writer was accepted: %v", err)
	}
}

func TestMethodPlanNormalizesWritesByDependenciesRatherThanIDs(t *testing.T) {
	plan := MethodPlan{
		Revision: 1, TaskHash: "task", Assurance: AssuranceA3, Reason: "create, run, then report",
		WorkPackages: []WorkPackage{
			{ID: "l3-report", Goal: "report the result", Dependencies: []string{"l3-run"}, Responsibility: WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"report"}, VerificationRefs: []string{"acceptance"}},
			{ID: "l3-create", Goal: "create the candidate", Responsibility: WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"candidate"}, VerificationRefs: []string{"acceptance"}},
			{ID: "l3-run", Goal: "run the candidate", Dependencies: []string{"l3-create"}, Responsibility: WorkL3, WriteScopeRefs: []string{"scope"}, ExpectedArtifacts: []string{"result"}, VerificationRefs: []string{"acceptance"}},
		},
	}
	normalized := plan.Normalize()
	want := []string{"l3-create", "l3-run", "l3-report"}
	for index, id := range want {
		if normalized.WorkPackages[index].ID != id {
			t.Fatalf("normalized package %d = %q, want %q: %+v", index, normalized.WorkPackages[index].ID, id, normalized.WorkPackages)
		}
	}
	if err := normalized.Validate(DefaultMethodGraphPolicy()); err != nil {
		t.Fatalf("dependency-serialized writes were rejected: %v", err)
	}
}

func TestMethodPlanCannotCreateGovernanceAuthority(t *testing.T) {
	plan := validMethodPlan("task")
	plan.WorkPackages[0].Responsibility = WorkResponsibility("harness")
	if err := plan.Validate(DefaultMethodGraphPolicy()); err == nil || !strings.Contains(err.Error(), "unsupported responsibility") {
		t.Fatalf("governance package accepted: %v", err)
	}
}
