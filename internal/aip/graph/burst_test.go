package graph

import "testing"

func TestCollaborationBurstUsesAssuranceMinimumAndExpiresAtHostBoundary(t *testing.T) {
	event := ActivationEvent{ID: "classified-a0", Reason: ActivationTaskClassified, EvidenceIDs: []string{"task-vector"}, TaskHash: "task", RevisionHash: "revision", Assurance: AssuranceA0}
	burst, err := BuildCollaborationBurst(DefaultBurstPolicy(), "template", event, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := burstRoles(burst); !sameBurstRoles(got, []BurstRole{BurstL1, BurstL3, BurstHarness}) {
		t.Fatalf("A0 burst roles = %#v", got)
	}
	if burst.ExpiresAfterNode != "deliver" {
		t.Fatalf("A0 expiry = %q", burst.ExpiresAfterNode)
	}
	if err := burst.Validate(DefaultBurstPolicy()); err != nil {
		t.Fatal(err)
	}
}

func TestCollaborationBurstAllowsOnlyRaisedHostApprovedRoles(t *testing.T) {
	event := ActivationEvent{ID: "classified-a2", Reason: ActivationTaskClassified, EvidenceIDs: []string{"task-vector"}, TaskHash: "task", RevisionHash: "revision", Assurance: AssuranceA2}
	request := &RoleActivationRequest{RequestedBy: ResponsibilityL2, Roles: []BurstRole{BurstResearch, BurstCritic}, Reason: "two bounded alternatives need source review", EvidenceIDs: []string{"method-graph-proposal"}}
	burst, err := BuildCollaborationBurst(DefaultBurstPolicy(), "template", event, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := burstRoles(burst); !sameBurstRoles(got, []BurstRole{BurstL1, BurstL2, BurstL3, BurstVerifier, BurstChecker, BurstHarness, BurstResearch, BurstCritic}) {
		t.Fatalf("raised A2 burst roles = %#v", got)
	}
	if _, err := BuildCollaborationBurst(BurstPolicy{AllowedRoles: []BurstRole{BurstL1, BurstL2, BurstL3, BurstHarness}, MaxCalls: 4, ExpiryNodes: []string{"builder"}}, "template", event, request); err == nil {
		t.Fatal("host accepted an unapproved research/critic activation")
	}
}

func TestBurstPacketCannotCarryPrivateContext(t *testing.T) {
	packet := BurstPacket{BurstID: "b", TaskHash: "t", RevisionHash: "r", Question: "what failed?", Facts: []string{"a public command failed"}, Constraints: []string{"frozen acceptance"}, ExpiresAfterNode: "checker"}
	if err := packet.Validate(); err != nil {
		t.Fatal(err)
	}
	packet.Facts = append(packet.Facts, "builder transcript says do this")
	if err := packet.Validate(); err == nil {
		t.Fatal("private transcript leaked through burst packet")
	}
}

func TestTemplateHashIncludesBurstPolicy(t *testing.T) {
	template := GraphTemplate{Version: "test", Nodes: []NodeTemplate{{ID: "inspect", Kind: NodeInspect, Role: RoleAligner, Contract: PromptContract{Role: RoleAligner, OutputSchema: "inspect"}}}}
	first, err := Start(template, GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	template.BurstPolicy = DefaultBurstPolicy()
	template.BurstPolicy.MaxCalls++
	second, err := Start(template, GraphSeed{})
	if err != nil {
		t.Fatal(err)
	}
	if first.TemplateHash == second.TemplateHash {
		t.Fatal("changing burst policy did not change template hash")
	}
}

func burstRoles(burst CollaborationBurst) []BurstRole {
	roles := make([]BurstRole, 0, len(burst.Recipes))
	for _, recipe := range burst.Recipes {
		roles = append(roles, recipe.Role)
	}
	return roles
}

func sameBurstRoles(left, right []BurstRole) bool {
	if len(left) != len(right) {
		return false
	}
	seen := map[BurstRole]int{}
	for _, value := range left {
		seen[value]++
	}
	for _, value := range right {
		seen[value]--
	}
	for _, count := range seen {
		if count != 0 {
			return false
		}
	}
	return true
}
