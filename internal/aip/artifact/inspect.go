// Package artifact materializes authenticated AIP task inputs into bounded
// model-consumable text or images. It does not grant access or decide outcomes.
package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"reasonix/internal/aip/work"
)

const (
	MaxExtractedTextBytes = 64 * 1024
	maxImageBytes         = 10 * 1024 * 1024
	maxArchiveBytes       = 64 * 1024 * 1024
)

type PDFText struct {
	Text      string
	Extractor string
	Truncated bool
}

type PDFExtractor func(context.Context, string, int) (PDFText, error)

type Option func(*Inspector)

// WithoutProcessExtractors composes in-process materializers only. Callers
// that cannot supply a process execution boundary must not launch extractors.
func WithoutProcessExtractors() Option {
	return func(inspector *Inspector) { inspector.extractPDF = nil }
}

func WithPDFExtractor(extractor PDFExtractor) Option {
	return func(inspector *Inspector) {
		if extractor != nil {
			inspector.extractPDF = extractor
		}
	}
}

// Inspector is one read-only execution capability over the exact inputs in a
// Task Contract. Authority is checked by the caller's Gate, not inferred here.
type Inspector struct {
	inputs     []work.InputArtifact
	extractPDF PDFExtractor
}

func NewInspector(inputs []work.InputArtifact, options ...Option) (*Inspector, error) {
	inspector := &Inspector{inputs: append([]work.InputArtifact(nil), inputs...), extractPDF: ExtractPDFText}
	seen := make(map[string]struct{}, len(inputs))
	for _, input := range inputs {
		if strings.TrimSpace(input.Path) == "" || !filepath.IsAbs(input.Path) {
			return nil, fmt.Errorf("artifact input path must be absolute")
		}
		key := comparisonPath(input.Path)
		if _, exists := seen[key]; exists {
			return nil, fmt.Errorf("duplicate artifact input %s", input.Path)
		}
		seen[key] = struct{}{}
	}
	for _, option := range options {
		option(inspector)
	}
	return inspector, nil
}

func (i *Inspector) Name() string { return "inspect_artifact" }

func (i *Inspector) Description() string {
	return "Inspect an exact task input. Returns bounded text for text, DOCX, and text-layer PDF inputs; image inputs are attached through the model image channel when supported."
}

func (i *Inspector) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Absolute path of a task input listed in the Task Contract"}},"required":["path"]}`)
}

func (i *Inspector) ReadOnly() bool { return true }

func (i *Inspector) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	text, _, err := i.ExecuteWithImages(ctx, args)
	return text, err
}

func (i *Inspector) ExecuteWithImages(ctx context.Context, args json.RawMessage) (string, []string, error) {
	var request struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &request); err != nil {
		return "", nil, fmt.Errorf("invalid args: %w", err)
	}
	input, ok := i.inputForPath(strings.TrimSpace(request.Path))
	if !ok {
		return "", nil, fmt.Errorf("path is not a registered task input")
	}
	header, err := readCurrentPrefix(input, 512)
	if err != nil {
		return "", nil, err
	}
	kind, mime := classify(input, header)
	switch kind {
	case "docx":
		raw, err := readCurrentFile(input, maxArchiveBytes)
		if err != nil {
			return "", nil, err
		}
		text, truncated, err := extractDOCX(raw, MaxExtractedTextBytes)
		if err != nil {
			return "", nil, err
		}
		return formatTextResult("DOCX", input, "standard-library ZIP/XML", text, truncated), nil, nil
	case "pdf":
		if i.extractPDF == nil {
			return "", nil, fmt.Errorf("PDF text extraction unavailable: process extractor is not composed")
		}
		if err := validateCurrent(input); err != nil {
			return "", nil, err
		}
		result, err := i.extractPDF(ctx, input.Path, MaxExtractedTextBytes)
		if err != nil {
			return "", nil, fmt.Errorf("PDF task input %s: text extraction unavailable: %w", input.DisplayName, err)
		}
		if err := validateCurrent(input); err != nil {
			return "", nil, err
		}
		return formatTextResult("PDF", input, result.Extractor, result.Text, result.Truncated), nil, nil
	case "image":
		raw, err := readCurrentFile(input, maxImageBytes)
		if err != nil {
			return "", nil, err
		}
		dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
		return fmt.Sprintf("[Image task input %s, %s, %d bytes. The image is attached through the structural image channel; whether its contents can be understood depends on the selected model's vision support.]", input.DisplayName, mime, len(raw)), []string{dataURL}, nil
	case "text":
		text, truncated, err := readCurrentText(input, MaxExtractedTextBytes)
		if err != nil {
			return "", nil, err
		}
		return formatTextResult("text", input, "local file reader", text, truncated), nil, nil
	default:
		return "", nil, fmt.Errorf("task input %s has no available local materializer", input.DisplayName)
	}
}

func (i *Inspector) inputForPath(path string) (work.InputArtifact, bool) {
	if path == "" || !filepath.IsAbs(path) {
		return work.InputArtifact{}, false
	}
	key := comparisonPath(path)
	for _, input := range i.inputs {
		if comparisonPath(input.Path) == key {
			return input, true
		}
	}
	return work.InputArtifact{}, false
}

func classify(input work.InputArtifact, header []byte) (kind, mime string) {
	media := strings.ToLower(strings.TrimSpace(input.MediaType))
	ext := strings.ToLower(filepath.Ext(input.Path))
	detected := http.DetectContentType(header)
	if bytes.Contains(header, []byte("%PDF-")) || media == "application/pdf" {
		return "pdf", "application/pdf"
	}
	if bytes.HasPrefix(header, []byte("PK")) && (ext == ".docx" || strings.Contains(media, "wordprocessingml.document")) {
		return "docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	}
	if strings.HasPrefix(detected, "image/") {
		return "image", detected
	}
	if strings.HasPrefix(media, "image/") {
		return "image", media
	}
	if strings.HasPrefix(media, "text/") || strings.HasPrefix(detected, "text/") ||
		media == "application/json" || media == "application/xml" {
		return "text", media
	}
	return "binary", media
}

func readCurrentPrefix(input work.InputArtifact, limit int64) ([]byte, error) {
	if err := validateCurrent(input); err != nil {
		return nil, err
	}
	f, err := os.Open(input.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil, err
	}
	if err := validateCurrent(input); err != nil {
		return nil, err
	}
	return raw, nil
}

func readCurrentFile(input work.InputArtifact, limit int64) ([]byte, error) {
	if input.Size > limit {
		return nil, fmt.Errorf("task input %s exceeds the %d-byte local materialization limit", input.DisplayName, limit)
	}
	raw, err := os.ReadFile(input.Path)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) != input.Size || digest(raw) != input.SHA256 {
		return nil, fmt.Errorf("task input %s changed after registration", input.ID)
	}
	return raw, nil
}

func readCurrentText(input work.InputArtifact, limit int) (string, bool, error) {
	if err := validateCurrent(input); err != nil {
		return "", false, err
	}
	f, err := os.Open(input.Path)
	if err != nil {
		return "", false, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	closeErr := f.Close()
	if err != nil {
		return "", false, err
	}
	if closeErr != nil {
		return "", false, closeErr
	}
	if err := validateCurrent(input); err != nil {
		return "", false, err
	}
	if bytes.IndexByte(raw[:min(len(raw), 8192)], 0) >= 0 {
		return "", false, fmt.Errorf("task input %s is binary", input.DisplayName)
	}
	truncated := len(raw) > limit
	if truncated {
		raw = raw[:limit]
		for len(raw) > 0 && !utf8.Valid(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	return strings.ToValidUTF8(string(raw), "�"), truncated, nil
}

func validateCurrent(input work.InputArtifact) error {
	info, err := os.Lstat(input.Path)
	if err != nil {
		return fmt.Errorf("validate task input %s: %w", input.ID, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != input.Size {
		return fmt.Errorf("task input %s changed after registration", input.ID)
	}
	f, err := os.Open(input.Path)
	if err != nil {
		return fmt.Errorf("validate task input %s: %w", input.ID, err)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, f)
	opened, statErr := f.Stat()
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if statErr != nil {
		return statErr
	}
	if closeErr != nil {
		return closeErr
	}
	if !os.SameFile(info, opened) || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != input.SHA256 {
		return fmt.Errorf("task input %s changed after registration", input.ID)
	}
	return nil
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func formatTextResult(kind string, input work.InputArtifact, extractor, text string, truncated bool) string {
	text = strings.TrimSpace(strings.ToValidUTF8(text, "�"))
	if text == "" {
		return fmt.Sprintf("[%s task input %s contains no extractable text. It may require OCR or a different local capability.]", kind, input.DisplayName)
	}
	marker := fmt.Sprintf("[%s text extracted from %s using %s", kind, input.DisplayName, extractor)
	if truncated {
		marker += fmt.Sprintf("; truncated to %d bytes", MaxExtractedTextBytes)
	}
	return marker + "]\n" + text
}

func comparisonPath(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}
