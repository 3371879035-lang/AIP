package graph

import "testing"

func TestCapabilityLeaseRequestIsEvidenceBoundAndTaskScoped(t *testing.T) {
	request, err := NewCapabilityLeaseRequest(
		"task-hash", "revision-hash", "read an official format specification",
		[]string{"src/parser.go"}, []string{"method-graph-proposal"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if request.ID == "" || request.ExpiresAfterNode != "deliver" {
		t.Fatalf("unexpected request: %#v", request)
	}
	if err := request.Validate(); err != nil {
		t.Fatal(err)
	}
	request.EvidenceIDs = nil
	if err := request.Validate(); err == nil {
		t.Fatal("capability request without evidence was accepted")
	}
}

func TestCapabilityLeaseRequestRejectsMultilineNeed(t *testing.T) {
	if _, err := NewCapabilityLeaseRequest("task", "revision", "look this up\nand install it", nil, []string{"method"}); err == nil {
		t.Fatal("multiline capability request was accepted")
	}
}
