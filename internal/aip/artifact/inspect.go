// Package artifact materializes authorized files into bounded model-consumable
// text or images. It does not grant access or decide outcomes.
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
	"reasonix/internal/proc"
	"reasonix/internal/tool"
)

const (
	// Leave room for the result header and execution-loop metadata.
	MaxExtractedTextBytes = tool.MaxOutputBytes / 2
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

// WithAccessToken selects local I/O identity without moving input records or
// their trusted owner into that identity.
func WithAccessToken(token uintptr) Option {
	return func(inspector *Inspector) { inspector.accessToken = token }
}

// WithAdditionalInputs reads user inputs from the conversation owner at use
// time. It neither registers files nor changes the caller's Authority Gate.
func WithAdditionalInputs(source func() ([]work.InputArtifact, error)) Option {
	return func(inspector *Inspector) { inspector.additionalInputs = source }
}

// WithoutProcessExtractors composes in-process materializers only. Callers
// that cannot supply a process execution boundary must not launch extractors.
func WithoutProcessExtractors() Option {
	return func(inspector *Inspector) {
		inspector.inProcessOnly = true
		inspector.extractPDF = func(ctx context.Context, path string, limit int) (PDFText, error) {
			text, truncated, err := extractNativePDFText(ctx, path, limit)
			return PDFText{Text: text, Extractor: "AIP native PDF reader", Truncated: truncated}, err
		}
	}
}

func WithPDFExtractor(extractor PDFExtractor) Option {
	return func(inspector *Inspector) {
		if extractor != nil {
			inspector.extractPDF = extractor
			inspector.inProcessOnly = false
		}
	}
}

// Inspector parses files after the caller's Authority Gate permits access.
// Registered inputs retain their task-bound identities; other files use a
// current observation without becoming task inputs.
type Inspector struct {
	accessToken      uintptr
	inProcessOnly    bool
	inputs           []work.InputArtifact
	extractPDF       PDFExtractor
	additionalInputs func() ([]work.InputArtifact, error)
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
	return "Inspect an authorized file. Returns text for text, DOCX, and text-layer PDF files; use next_offset to continue a truncated result. Images are attached through the model image channel when supported."
}

func (i *Inspector) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"Absolute path of the file to inspect"},"offset":{"type":"integer","minimum":0,"description":"UTF-8 byte offset from a previous result's next_offset; omit to read the beginning"}},"required":["path"]}`)
}

func (i *Inspector) ReadOnly() bool { return true }

// ProcessExtractorsDisabled reports the caller's existing composition choice.
// Moving tool I/O to another identity must not silently change that choice.
func (i *Inspector) ProcessExtractorsDisabled() bool { return i.inProcessOnly }

// IsRegisteredInput distinguishes explicit user inputs from ordinary file
// observations. It does not grant read or disclosure Authority.
func (i *Inspector) IsRegisteredInput(args json.RawMessage) (bool, error) {
	var request struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &request); err != nil {
		return false, err
	}
	key := comparisonPath(strings.TrimSpace(request.Path))
	inputs := i.inputs
	if i.additionalInputs != nil {
		additional, err := i.additionalInputs()
		if err != nil {
			return false, err
		}
		inputs = append(append([]work.InputArtifact(nil), inputs...), additional...)
	}
	for _, input := range inputs {
		if comparisonPath(input.Path) == key {
			return true, nil
		}
	}
	return false, nil
}

func (i *Inspector) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	text, _, err := i.ExecuteWithImages(ctx, args)
	return text, err
}

func (i *Inspector) ExecuteWithImages(ctx context.Context, args json.RawMessage) (string, []string, error) {
	var request struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
	}
	if err := json.Unmarshal(args, &request); err != nil {
		return "", nil, fmt.Errorf("invalid args: %w", err)
	}
	if request.Offset < 0 || request.Offset+MaxExtractedTextBytes < request.Offset {
		return "", nil, fmt.Errorf("invalid text offset")
	}
	input, err := i.inputForPath(ctx, strings.TrimSpace(request.Path))
	if err != nil {
		return "", nil, err
	}
	var text string
	var images []string
	err = proc.RunAs(ctx, i.accessToken, func(ctx context.Context) error {
		text, images, err = i.inspect(ctx, input, request.Offset)
		return err
	})
	return text, images, err
}

func (i *Inspector) inspect(ctx context.Context, input work.InputArtifact, offset int) (string, []string, error) {
	limit := offset + MaxExtractedTextBytes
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
		text, truncated, err := extractDOCX(raw, limit)
		if err != nil {
			return "", nil, err
		}
		return formatTextResult("DOCX", input, "standard-library ZIP/XML", text, offset, truncated), nil, nil
	case "pdf":
		if err := validateCurrent(input); err != nil {
			return "", nil, err
		}
		result, err := i.extractPDF(ctx, input.Path, limit)
		if err != nil {
			return "", nil, fmt.Errorf("PDF file %s: text extraction unavailable: %w", input.DisplayName, err)
		}
		if err := validateCurrent(input); err != nil {
			return "", nil, err
		}
		return formatTextResult("PDF", input, result.Extractor, result.Text, offset, result.Truncated), nil, nil
	case "image":
		raw, err := readCurrentFile(input, maxImageBytes)
		if err != nil {
			return "", nil, err
		}
		dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
		return fmt.Sprintf("[Image file %s, %s, %d bytes. The image is attached through the structural image channel; whether its contents can be understood depends on the selected model's vision support.]", input.DisplayName, mime, len(raw)), []string{dataURL}, nil
	case "text":
		text, truncated, err := readCurrentText(input, limit)
		if err != nil {
			return "", nil, err
		}
		return formatTextResult("text", input, "local file reader", text, offset, truncated), nil, nil
	default:
		return "", nil, fmt.Errorf("file %s has no available local materializer", input.DisplayName)
	}
}

func (i *Inspector) inputForPath(ctx context.Context, path string) (work.InputArtifact, error) {
	if path == "" || !filepath.IsAbs(path) {
		return work.InputArtifact{}, fmt.Errorf("artifact path must be absolute")
	}
	key := comparisonPath(path)
	if i.additionalInputs != nil {
		inputs, err := i.additionalInputs()
		if err != nil {
			return work.InputArtifact{}, err
		}
		for index := len(inputs) - 1; index >= 0; index-- {
			if comparisonPath(inputs[index].Path) == key {
				return inputs[index], nil
			}
		}
	}
	for _, input := range i.inputs {
		if comparisonPath(input.Path) == key {
			return input, nil
		}
	}
	// Reuse stable-file validation for this observation only; do not persist it
	// or replace a registered input's identity with current bytes.
	var inputs []work.InputArtifact
	err := proc.RunAs(ctx, i.accessToken, func(context.Context) error {
		var err error
		inputs, err = work.RegisterInputs([]work.InputSpec{{Path: path}})
		return err
	})
	if err != nil {
		return work.InputArtifact{}, err
	}
	return inputs[0], nil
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
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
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
	raw, err := readCurrentPrefix(input, int64(limit)+1)
	if err != nil {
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

func formatTextResult(kind string, input work.InputArtifact, extractor, text string, offset int, truncated bool) string {
	text = strings.ToValidUTF8(text, "�")
	start := min(offset, len(text))
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	end := min(start+MaxExtractedTextBytes, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	truncated = truncated || end < len(text)
	text = text[start:end]
	if text == "" {
		if offset > 0 {
			return fmt.Sprintf("[%s file %s has no remaining extracted text at offset %d.]", kind, input.DisplayName, offset)
		}
		return fmt.Sprintf("[%s file %s contains no extractable text. It may require OCR or a different local capability.]", kind, input.DisplayName)
	}
	marker := fmt.Sprintf("[%s text extracted from %s using %s", kind, input.DisplayName, extractor)
	if truncated {
		marker += fmt.Sprintf("; truncated; next_offset=%d", end)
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
