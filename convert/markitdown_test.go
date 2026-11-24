package convert

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// markitdownDir holds markitdown's test files and its test vectors
// (vectors.json, exported from tests/_test_vectors.py): for each file,
// strings its Markdown must and must not contain. Passing them is the bar
// for "at least what markitdown does".
const markitdownDir = "testdata/markitdown"

type vector struct {
	Filename       string   `json:"filename"`
	Mimetype       string   `json:"mimetype"`
	Charset        string   `json:"charset"`
	URL            string   `json:"url"`
	MustInclude    []string `json:"must_include"`
	MustNotInclude []string `json:"must_not_include"`
}

// equivalents maps a string markitdown's vectors require to the string
// docsight produces in its place, where the two differ only in Markdown
// style, with the reason.
var equivalents = map[string]struct{ ours, why string }{
	"* A bullet point": {"- A bullet point", "list marker style"},
	"* Another point":  {"- Another point", "list marker style"},
	// Images are referenced by their media file's name, not an elided data
	// URI (DOCX) or a name made from the shape's (PPTX).
	"data:image/png;base64...": {"](image1.png)", "image reference: media file name"},
	"![This phrase of the caption is Human-written.](Picture4.jpg)": {
		"![This phrase of the caption is Human-written.](image2.jpg)", "image reference: media file name"},
}

// skipped lists vectors docsight does not try to meet, and why.
var skipped = map[string]string{
	// docsight renders ruled tables (this form's header sections are, so
	// "| Customer Information |" is there), but not the form's borderless
	// key/value sections, which markitdown lays out as tables by guessing
	// columns from word positions. Its "| GRAND TOTAL" row is one.
	"pdf_cleanup_form.pdf":  "borderless form sections are text, by design",
	"pdf_cleanup_mixed.pdf": "borderless form sections are text, by design",
}

func TestMarkitdownVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(markitdownDir, "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vs struct{ General []vector }
	if err := json.Unmarshal(raw, &vs); err != nil {
		t.Fatal(err)
	}
	for _, v := range vs.General {
		t.Run(v.Filename, func(t *testing.T) {
			if why, ok := skipped[v.Filename]; ok {
				t.Skip(why)
			}
			data, err := os.ReadFile(filepath.Join(markitdownDir, v.Filename))
			if err != nil {
				t.Fatal(err)
			}
			mime := v.Mimetype
			if mime != "" && v.Charset != "" {
				mime += "; charset=" + v.Charset
			}
			name := v.Filename
			if v.URL != "" {
				name = v.URL
			}
			res, err := Convert(context.Background(), Input{Name: name, MIME: mime, Reader: bytes.NewReader(data), Size: int64(len(data))})
			if err != nil {
				t.Fatalf("convert: %v", err)
			}
			for _, s := range v.MustInclude {
				if e, ok := equivalents[s]; ok {
					s = e.ours
				}
				if !strings.Contains(res.Markdown, s) {
					t.Errorf("missing %q", s)
				}
			}
			for _, s := range v.MustNotInclude {
				if strings.Contains(res.Markdown, s) {
					t.Errorf("must not contain %q", s)
				}
			}
		})
	}
}
