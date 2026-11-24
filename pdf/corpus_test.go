package pdf

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// corpus lists the sample PDFs with pdfminer goldens, and the password each
// opens with.
func corpus(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := filepath.Join("testdata", "pdfminer")
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".pdf") {
			rel, _ := filepath.Rel(root, path)
			files[filepath.ToSlash(rel)] = ""
		}
		return nil
	})
	for _, n := range []string{"aes-128", "aes-128-m", "aes-256", "aes-256-m", "base", "rc4-40", "rc4-128"} {
		files["encryption/"+n+".pdf"] = "foo"
	}
	files["encryption/aes-256-r6.pdf"] = "usersecret"
	return files
}

// TestCorpusPages opens every sample and checks its page count against
// pdfminer's.
func TestCorpusPages(t *testing.T) {
	for name, password := range corpus(t) {
		t.Run(name, func(t *testing.T) {
			stem := filepath.Join("testdata", "pdfminer", strings.TrimSuffix(name, ".pdf"))
			golden, err := os.ReadFile(stem + ".chars.json")
			if err != nil {
				t.Skip("pdfminer could not read it either")
			}
			var pages [][]any
			if err := json.Unmarshal(golden, &pages); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join("testdata", "pdfminer", name))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := OpenBytes(data, password)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			if got := len(doc.Pages()); got != len(pages) {
				t.Errorf("%d pages, pdfminer finds %d", got, len(pages))
			}
		})
	}
}
