package artifact_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/artifact"
	"reasonix/internal/aip/work"
)

func TestInspectorExtractsRegisteredDOCXWithoutShell(t *testing.T) {
	path := filepath.Join(t.TempDir(), "requirements.docx")
	writeDOCX(t, path, `<w:document xmlns:w="urn:w"><w:body><w:p><w:r><w:t>First requirement</w:t></w:r></w:p><w:p><w:r><w:t>Second requirement</w:t></w:r></w:p></w:body></w:document>`)
	input := registerOne(t, path, "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	inspector, err := artifact.NewInspector([]work.InputArtifact{input}, artifact.WithoutProcessExtractors())
	if err != nil {
		t.Fatal(err)
	}

	text, images, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 0 || !strings.Contains(text, "First requirement\nSecond requirement") {
		t.Fatalf("text=%q images=%d", text, len(images))
	}
}

func TestInspectorUsesBoundedPDFExtractor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 fake fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := registerOne(t, path, "application/pdf")
	called := false
	inspector, err := artifact.NewInspector([]work.InputArtifact{input}, artifact.WithPDFExtractor(
		func(_ context.Context, got string, limit int) (artifact.PDFText, error) {
			called = true
			if got != path || limit <= 0 || limit > 128*1024 {
				t.Fatalf("extract(path=%q, limit=%d)", got, limit)
			}
			return artifact.PDFText{Text: "Page one", Extractor: "test extractor", Truncated: true}, nil
		},
	))
	if err != nil {
		t.Fatal(err)
	}
	text, images, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if !called || len(images) != 0 || !strings.Contains(text, "Page one") ||
		!strings.Contains(text, "test extractor") || !strings.Contains(text, "truncated") {
		t.Fatalf("text=%q images=%d called=%v", text, len(images), called)
	}
}

func TestInspectorReturnsImageThroughStructuralChannel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "diagram.png")
	raw := []byte("\x89PNG\r\n\x1a\nfixture")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	input := registerOne(t, path, "image/png")
	inspector, err := artifact.NewInspector([]work.InputArtifact{input})
	if err != nil {
		t.Fatal(err)
	}
	text, images, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0] != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("images=%v", images)
	}
	if !strings.Contains(text, "selected model") || strings.Contains(text, base64.StdEncoding.EncodeToString(raw)) {
		t.Fatalf("image text=%q", text)
	}
}

func TestInspectorExtractionFailureIsNotSuccessfulObservation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	input := registerOne(t, path, "application/pdf")
	inspector, err := artifact.NewInspector([]work.InputArtifact{input}, artifact.WithPDFExtractor(func(context.Context, string, int) (artifact.PDFText, error) {
		return artifact.PDFText{}, fmt.Errorf("extractor unavailable")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path)); err == nil {
		t.Fatal("extraction failure became successful tool output")
	}
}

func TestInspectorWithoutProcessesDoesNotInvokeExtractor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.pdf")
	if err := os.WriteFile(path, []byte("%PDF-1.7 fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	input := registerOne(t, path, "application/pdf")
	called := false
	inspector, err := artifact.NewInspector([]work.InputArtifact{input}, artifact.WithPDFExtractor(func(context.Context, string, int) (artifact.PDFText, error) {
		called = true
		return artifact.PDFText{Text: "must not be read"}, nil
	}), artifact.WithoutProcessExtractors())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path)); err == nil || called {
		t.Fatalf("disabled extractor called=%v err=%v", called, err)
	}
}

func TestInspectorRejectsSiblingAndChangedInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registered.txt")
	sibling := filepath.Join(dir, "sibling.txt")
	if err := os.WriteFile(path, []byte("registered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("sibling"), 0o600); err != nil {
		t.Fatal(err)
	}
	input := registerOne(t, path, "text/plain")
	inspector, err := artifact.NewInspector([]work.InputArtifact{input})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, sibling)); err == nil || !strings.Contains(err.Error(), "not a registered task input") {
		t.Fatalf("sibling error=%v", err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inspector.ExecuteWithImages(context.Background(), pathArgs(t, path)); err == nil || !strings.Contains(err.Error(), "changed after registration") {
		t.Fatalf("changed input error=%v", err)
	}
}

func registerOne(t *testing.T, path, mediaType string) work.InputArtifact {
	t.Helper()
	inputs, err := work.RegisterInputs([]work.InputSpec{{Path: path, MediaType: mediaType}})
	if err != nil {
		t.Fatal(err)
	}
	return inputs[0]
}

func pathArgs(t *testing.T, path string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func writeDOCX(t *testing.T, path, documentXML string) {
	t.Helper()
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(documentXML)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
