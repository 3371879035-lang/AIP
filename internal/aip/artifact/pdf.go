package artifact

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	nativepdf "github.com/giraffesyo/pdf"

	"reasonix/internal/proc"
	"reasonix/internal/secrets"
)

const (
	pdfExtractTimeout   = 8 * time.Second
	pdfExtractWaitDelay = 1 * time.Second
)

func ExtractPDFText(ctx context.Context, path string, limit int) (PDFText, error) {
	if limit <= 0 {
		return PDFText{}, fmt.Errorf("PDF extraction limit must be positive")
	}
	if text, truncated, err := extractNativePDFText(ctx, path, limit); err == nil {
		return PDFText{Text: text, Extractor: "AIP native PDF reader", Truncated: truncated}, nil
	} else {
		return extractPDFTextFallback(ctx, path, limit, err)
	}
}

func extractNativePDFText(parent context.Context, path string, limit int) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(parent, pdfExtractTimeout)
	defer cancel()
	doc, err := nativepdf.Extract(ctx, f, info.Size())
	if err != nil {
		return "", false, err
	}
	return truncatePDFText(doc.Text(), limit)
}

func extractPDFTextFallback(ctx context.Context, path string, limit int, nativeErr error) (PDFText, error) {
	var processErr error
	if executable, err := exec.LookPath("pdftotext"); err == nil {
		if text, truncated, err := runPDFTextCommand(ctx, executable, []string{"-enc", "UTF-8", "-layout", path, "-"}, limit); err == nil {
			return PDFText{Text: text, Extractor: "pdftotext", Truncated: truncated}, nil
		} else {
			processErr = err
		}
	}
	python, err := findPython()
	if err != nil {
		if processErr != nil {
			return PDFText{}, fmt.Errorf("native PDF extraction failed (%v), pdftotext failed (%v), and installed Python PDF libraries are unavailable", nativeErr, processErr)
		}
		return PDFText{}, fmt.Errorf("native PDF extraction failed (%v), and external PDF extraction is unavailable", nativeErr)
	}
	text, truncated, err := runPDFTextCommand(ctx, python, []string{"-c", pythonPDFExtractScript, path}, limit)
	if err != nil {
		if processErr != nil {
			return PDFText{}, fmt.Errorf("native PDF extraction failed (%v), pdftotext failed (%v), Python PDF extraction failed (%w)", nativeErr, processErr, err)
		}
		return PDFText{}, fmt.Errorf("native PDF extraction failed (%v), Python PDF extraction failed (%w)", nativeErr, err)
	}
	return PDFText{Text: text, Extractor: "installed Python PDF library", Truncated: truncated}, nil
}

func truncatePDFText(value string, limit int) (string, bool, error) {
	if len(value) <= limit {
		return value, false, nil
	}
	value = value[:limit]
	for value != "" && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value, true, nil
}

func findPython() (string, error) {
	for _, name := range []string{"python3", "python", "py"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("Python launcher not found")
}

func runPDFTextCommand(parent context.Context, name string, args []string, limit int) (string, bool, error) {
	ctx, cancel := context.WithTimeout(parent, pdfExtractTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = secrets.ProcessEnv()
	if err := proc.ApplyAccessToken(cmd, proc.AccessToken(ctx)); err != nil {
		return "", false, err
	}
	proc.SetCancelKillsTree(cmd)
	cmd.WaitDelay = pdfExtractWaitDelay
	proc.HideWindow(cmd)
	stdout := &limitedBuffer{limit: limit}
	stderr := &limitedBuffer{limit: limit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	waitErr := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return "", false, fmt.Errorf("PDF text extraction timed out")
	}
	if waitErr != nil {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			if stderr.Truncated() {
				message += "\n...[truncated]..."
			}
			return "", false, fmt.Errorf("%w: %s", waitErr, message)
		}
		return "", false, waitErr
	}
	return stdout.String(), stdout.Truncated(), nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(data) > remaining {
			_, _ = b.buf.Write(data[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(data)
		}
	} else if len(data) > 0 {
		b.truncated = true
	}
	return len(data), nil
}

func (b *limitedBuffer) String() string  { return b.buf.String() }
func (b *limitedBuffer) Truncated() bool { return b.truncated }

const pythonPDFExtractScript = `
import sys

path = sys.argv[1]

try:
    from pypdf import PdfReader
except Exception:
    try:
        from PyPDF2 import PdfReader
    except Exception:
        PdfReader = None

if PdfReader is not None:
    reader = PdfReader(path)
    for page in reader.pages:
        text = page.extract_text() or ""
        if text:
            print(text)
    sys.exit(0)

try:
    import pdfplumber
except Exception as exc:
    raise SystemExit("no supported Python PDF library found") from exc

with pdfplumber.open(path) as pdf:
    for page in pdf.pages:
        text = page.extract_text() or ""
        if text:
            print(text)
`
