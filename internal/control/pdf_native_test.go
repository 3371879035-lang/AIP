package control

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractPDFTextDefaultDoesNotRequireExternalRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "authorized-input.pdf")
	if err := os.WriteFile(path, minimalTextPDF("AIP native PDF input"), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := extractPDFTextDefault(path)
	if err != nil {
		t.Fatalf("extractPDFTextDefault() error = %v", err)
	}
	if !strings.Contains(result.text, "AIP native PDF input") {
		t.Fatalf("extracted text = %q", result.text)
	}
	if result.tool != "AIP native PDF reader" {
		t.Fatalf("tool = %q", result.tool)
	}
}

func TestReadPDFRefWithoutTextRequestsOCRInsteadOfExternalRuntime(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(path, minimalTextPDF(""), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	result := readPDFRef(path, info.Size())
	if !strings.Contains(result, "no extractable text") || !strings.Contains(result, "OCR") {
		t.Fatalf("image-only PDF result = %q", result)
	}
	if strings.Contains(result, "Python") || strings.Contains(result, "pdftotext") {
		t.Fatalf("image-only PDF leaked an external-runtime dependency: %q", result)
	}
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
