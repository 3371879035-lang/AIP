package artifact

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractPDFTextDoesNotRequireExternalRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "authorized-input.pdf")
	if err := os.WriteFile(path, minimalTextPDF("AIP native PDF input"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := ExtractPDFText(context.Background(), path, MaxExtractedTextBytes)
	if err != nil {
		t.Fatalf("ExtractPDFText() error = %v", err)
	}
	if !strings.Contains(result.Text, "AIP native PDF input") {
		t.Fatalf("extracted text = %q", result.Text)
	}
	if result.Extractor != "AIP native PDF reader" {
		t.Fatalf("extractor = %q", result.Extractor)
	}
}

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

func minimalTextPDF(text string) []byte {
	text = strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)").Replace(text)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	stream := "BT /F1 12 Tf 72 720 Td (" + text + ") Tj ET"
	objects = append(objects, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))

	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for index, object := range objects {
		offsets[index+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", index+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	return out.Bytes()
}
