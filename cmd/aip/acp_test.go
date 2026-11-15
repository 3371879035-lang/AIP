package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestACPCommandAdvertisesAIPWithoutStartingLegacyController(t *testing.T) {
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}` + "\n")
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"acp"}, input, &stdout, &stderr); code != 0 {
		t.Fatalf("code=%d stderr=%s", code, stderr.String())
	}
	var response struct {
		Result struct {
			AgentInfo struct {
				Name string `json:"name"`
			} `json:"agentInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &response); err != nil {
		t.Fatal(err)
	}
	if response.Result.AgentInfo.Name != "AIP" {
		t.Fatalf("agent = %q", response.Result.AgentInfo.Name)
	}
	if strings.Contains(stderr.String(), "Reasonix") || strings.Contains(stderr.String(), "Controller") {
		t.Fatalf("legacy product leaked: %s", stderr.String())
	}
}
