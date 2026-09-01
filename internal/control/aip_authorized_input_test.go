package control

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/aip/contract"
)

func TestAIPAuthorizedWordInputIsReadableDuringUnderstanding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "training-plan.docx")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	document, err := archive.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = document.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="urn:test"><w:body><w:p><w:r><w:t>First training requirement</w:t></w:r></w:p><w:p><w:r><w:t>第二项验收标准</w:t></w:r></w:p></w:body></w:document>`))
	if err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	authority := contract.NormalizeAuthorityEnvelope(contract.AuthorityEnvelope{
		ProjectRoot: filepath.Dir(path),
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
		},
		Inputs: []contract.AuthorityInput{{
			ID: "input-word", Kind: contract.AuthorityInputFile, LocalPath: path,
			DisplayName: "training-plan.docx",
			Capabilities: []contract.AuthorityCapability{
				contract.AuthorityReadLocal,
				contract.AuthorityDiscloseModel,
			},
		}},
	})
	block := aipAuthorizedInputBlock(authority)
	for _, expected := range []string{"First training requirement", "第二项验收标准", "built-in Open XML reader"} {
		if !strings.Contains(block, expected) {
			t.Fatalf("authorized Word input omitted %q:\n%s", expected, block)
		}
	}
	if strings.Contains(block, "binary file") || strings.Contains(block, "content is withheld") {
		t.Fatalf("authorized Word input remained opaque after Host authority:\n%s", block)
	}
}

func TestAIPAuthorizedPDFInputIsReadableDuringUnderstanding(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	path := filepath.Join(t.TempDir(), "research-plan.pdf")
	if err := os.WriteFile(path, minimalTextPDF("AIP authorized PDF research plan"), 0o600); err != nil {
		t.Fatal(err)
	}

	authority := contract.AuthorityEnvelope{
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
			contract.AuthorityDiscloseModel,
		},
		Inputs: []contract.AuthorityInput{{
			ID:          "pdf-plan",
			Kind:        contract.AuthorityInputFile,
			DisplayName: "research-plan.pdf",
			LocalPath:   path,
			Capabilities: []contract.AuthorityCapability{
				contract.AuthorityReadLocal,
				contract.AuthorityDiscloseModel,
			},
		}},
	}

	block := aipAuthorizedInputBlock(authority)
	for _, want := range []string{"research-plan.pdf", "AIP native PDF reader", "AIP authorized PDF research plan"} {
		if !strings.Contains(block, want) {
			t.Fatalf("authorized PDF input missing %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "text extraction unavailable") {
		t.Fatalf("authorized PDF input still depends on an unavailable external extractor:\n%s", block)
	}
}

func TestAIPInputContentRequiresDisclosureAuthority(t *testing.T) {
	authority := contract.AuthorityEnvelope{
		ProjectRoot: t.TempDir(),
		Capabilities: []contract.AuthorityCapability{
			contract.AuthorityReadLocal,
		},
		Inputs: []contract.AuthorityInput{{
			ID: "local-only", Kind: contract.AuthorityInputFile, LocalPath: "private.docx",
			Capabilities: []contract.AuthorityCapability{contract.AuthorityReadLocal},
		}},
	}
	if block := aipAuthorizedInputBlock(authority); block != "" {
		t.Fatalf("input without DISCLOSE_TO_MODEL entered the model context: %s", block)
	}
}
