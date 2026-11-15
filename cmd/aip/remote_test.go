package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestRemoteCommandRequiresOneHost(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"remote"}, strings.NewReader(""), &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "requires one SSH host") {
		t.Fatalf("code=%d stderr=%q", code, stderr.String())
	}
}

func TestHelpNamesRemoteAIPTransport(t *testing.T) {
	var stdout bytes.Buffer
	if code := run(context.Background(), []string{"help"}, strings.NewReader(""), &stdout, &bytes.Buffer{}); code != 0 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(stdout.String(), "aip remote") || strings.Contains(stdout.String(), "reasonix remote") {
		t.Fatalf("help=%q", stdout.String())
	}
}
