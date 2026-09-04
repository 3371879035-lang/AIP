package artifact

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestRunPDFTextCommandCapsStderr(t *testing.T) {
	t.Setenv("GO_WANT_AIP_PDF_STDERR_HELPER", "1")
	_, _, err := runPDFTextCommand(context.Background(), os.Args[0], []string{"-test.run=TestPDFStderrHelperProcess", "--"}, MaxExtractedTextBytes)
	if err == nil {
		t.Fatal("expected helper command to fail")
	}
	message := err.Error()
	if !strings.Contains(message, "truncated") {
		t.Fatalf("expected stderr truncation marker, got: %q", message)
	}
	if len(message) > MaxExtractedTextBytes+1024 {
		t.Fatalf("stderr error grew too large: len=%d", len(message))
	}
}

func TestPDFStderrHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_AIP_PDF_STDERR_HELPER") != "1" {
		return
	}
	_, _ = os.Stderr.WriteString(strings.Repeat("x", MaxExtractedTextBytes+4096))
	os.Exit(7)
}
