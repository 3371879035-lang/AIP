package smokefixture

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefinitionsKeepImplementationAndTestsSeparate(t *testing.T) {
	for _, caseID := range []string{"004", "005", "006"} {
		descriptor, err := Definition(caseID)
		if err != nil {
			t.Fatal(err)
		}
		if descriptor.ImplementationPath == "" || descriptor.OriginalSource == descriptor.CorrectedSource {
			t.Fatalf("case %s has no real implementation change", caseID)
		}
		if descriptor.Files[descriptor.ImplementationPath] != descriptor.OriginalSource {
			t.Fatalf("case %s source does not match its frozen baseline", caseID)
		}
		if _, ok := descriptor.Files[".aip/verify.json"]; !ok {
			t.Fatalf("case %s has no trusted verification command", caseID)
		}
	}
}

func TestWriteCreatesBoundedFixture(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fixture")
	descriptor, err := Write(root, "004")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, descriptor.ImplementationPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != descriptor.OriginalSource {
		t.Fatal("fixture did not preserve the frozen source")
	}
}
