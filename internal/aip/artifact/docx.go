package artifact

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxDocumentXMLBytes = 16 * 1024 * 1024

func extractDOCX(raw []byte, limit int) (string, bool, error) {
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", false, fmt.Errorf("open DOCX package: %w", err)
	}
	parts := make([]*zip.File, 0)
	for _, file := range reader.File {
		if isWordTextPart(file.Name) {
			if file.UncompressedSize64 > maxDocumentXMLBytes {
				return "", false, fmt.Errorf("DOCX XML part %s exceeds the local expansion limit", file.Name)
			}
			parts = append(parts, file)
		}
	}
	if len(parts) == 0 {
		return "", false, fmt.Errorf("DOCX has no readable Word XML parts")
	}
	sort.Slice(parts, func(i, j int) bool {
		if parts[i].Name == "word/document.xml" {
			return true
		}
		if parts[j].Name == "word/document.xml" {
			return false
		}
		return parts[i].Name < parts[j].Name
	})
	var output strings.Builder
	truncated := false
	for _, part := range parts {
		text, err := readWordXML(part)
		if err != nil {
			return "", false, err
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if output.Len() != 0 {
			output.WriteString("\n\n")
		}
		remaining := limit - output.Len()
		if remaining <= 0 {
			truncated = true
			break
		}
		if len(text) > remaining {
			for remaining > 0 && !utf8.RuneStart(text[remaining]) {
				remaining--
			}
			output.WriteString(text[:remaining])
			truncated = true
			break
		}
		output.WriteString(text)
	}
	return output.String(), truncated, nil
}

func isWordTextPart(name string) bool {
	if name == "word/document.xml" || name == "word/footnotes.xml" ||
		name == "word/endnotes.xml" || name == "word/comments.xml" {
		return true
	}
	return strings.HasPrefix(name, "word/header") && strings.HasSuffix(name, ".xml") ||
		strings.HasPrefix(name, "word/footer") && strings.HasSuffix(name, ".xml")
}

func readWordXML(file *zip.File) (string, error) {
	r, err := file.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	decoder := xml.NewDecoder(io.LimitReader(r, maxDocumentXMLBytes+1))
	var output strings.Builder
	lastWasBreak := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse DOCX part %s: %w", file.Name, err)
		}
		switch value := token.(type) {
		case xml.StartElement:
			switch value.Name.Local {
			case "t", "instrText", "delText":
				var text string
				if err := decoder.DecodeElement(&text, &value); err != nil {
					return "", err
				}
				output.WriteString(text)
				lastWasBreak = false
			case "tab":
				output.WriteByte('\t')
				lastWasBreak = false
			case "br", "cr":
				if !lastWasBreak && output.Len() > 0 {
					output.WriteByte('\n')
					lastWasBreak = true
				}
			}
		case xml.EndElement:
			if value.Name.Local == "p" || value.Name.Local == "tr" {
				if output.Len() > 0 && !lastWasBreak {
					output.WriteByte('\n')
					lastWasBreak = true
				}
			}
		}
	}
	return strings.TrimSpace(output.String()), nil
}
