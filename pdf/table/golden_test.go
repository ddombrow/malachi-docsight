package table

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ddombrow/malachi-docsight/pdf"
	"github.com/ddombrow/malachi-docsight/pdf/extract"
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// Goldens are recorded by testdata/gen_pdfplumber.py: the committed
// pdfminer samples, and DOCSIGHT_TABLE_CORPUS if set (a local copy of
// pdfplumber's test PDFs, or the pdf.js corpus).
func corpora() []string {
	dirs := []string{"../testdata/pdfminer"}
	for _, d := range strings.Fields(os.Getenv("DOCSIGHT_TABLE_CORPUS")) {
		dirs = append(dirs, d)
	}
	return dirs
}

var passwords = map[string]string{"encryption/aes-256-r6.pdf": "usersecret"}

func init() {
	for _, n := range []string{"aes-128", "aes-128-m", "aes-256", "aes-256-m", "base", "rc4-40", "rc4-128"} {
		passwords["encryption/"+n+".pdf"] = "foo"
	}
}

// deviations lists files whose tables docsight deliberately does not match.
var deviations = map[string]string{
	// pdfminer finds no page in its page tree; docsight does, so the page
	// counts differ (see pdf/README.md).
	"issue-297-example.pdf": "docsight reads a page pdfminer cannot",
	// Where pdfminer departs from the PDF specification in drawing paths,
	// docsight follows it (pdf/README.md, each pinned by a unit test):
	// F fills like f; pdfminer's do_F does nothing.
	"perf_paths_operators.pdf": "spec: F fills a path",
	// A form's cm is undone when the form ends (Do is wrapped in q/Q);
	// pdfminer leaves it on its device, misplacing what follows.
	"hidden_oc_form_cm.pdf": "spec: a form's matrix ends with the form",
	// A stream whose Length cuts it short is repaired from endstream.
	"issue15150.pdf": "repair: stream Length too short",
	// A page whose content stream is also a form it draws: pdfminer's
	// cycle check refuses the form; drawing it once is not a cycle.
	"issue18894.pdf": "page content reused as a form",
	// Files that differ from pdfminer's text goldens too
	// (pdf/extract/golden_test.go has the reasons).
	"Test-plusminus.pdf":              "spec: unknown escape keeps its character",
	"bug1978317.pdf":                  "docsight reads text pdfminer cannot",
	"issue9418.pdf":                   "docsight reads text pdfminer cannot",
	"prefilled_f1040.pdf":             "docsight reads text pdfminer cannot",
	"GHOSTSCRIPT-698804-1-fuzzed.pdf": "damaged; pages differ",
	"issue18986.pdf":                  "damaged; pages differ",
	"issue7229.pdf":                   "damaged; pages differ",
	"poppler-85140-0.pdf":             "damaged; pages differ",
	"REDHAT-1531897-0.pdf":            "damaged; pages differ",
	"issue15893_reduced.pdf":          "repair takes the newest trailer",
}

type goldenPage struct {
	Paths  [][]any `json:"paths"`
	Tables []struct {
		BBox [4]float64  `json:"bbox"`
		Rows [][]*string `json:"rows"`
	} `json:"tables"`
}

func pages(t *testing.T, dir, name string) []*layout.Page {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := pdf.OpenBytes(data, passwords[name])
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	ex := extract.New(doc)
	ex.Paths = true
	var out []*layout.Page
	for i, p := range doc.Pages() {
		lp, _ := ex.Page(context.Background(), p, i+1)
		out = append(out, lp)
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) <= 0.02 }

func ourPaths(items []layout.Item, h float64) [][]any {
	var out [][]any
	byKind := map[layout.PathKind][][]any{}
	var walk func([]layout.Item)
	walk = func(items []layout.Item) {
		for _, it := range items {
			switch v := it.(type) {
			case *layout.Path:
				byKind[v.Kind] = append(byKind[v.Kind], []any{v.X0, h - v.Y1, v.X1, h - v.Y0})
			case *layout.Figure:
				walk(v.Items)
			}
		}
	}
	walk(items)
	for _, k := range []layout.PathKind{layout.PathLine, layout.PathRect, layout.PathCurve} {
		name := map[layout.PathKind]string{layout.PathLine: "line", layout.PathRect: "rect", layout.PathCurve: "curve"}[k]
		for _, p := range byKind[k] {
			out = append(out, append([]any{name}, p...))
		}
	}
	return out
}

func TestGoldenTables(t *testing.T) {
	for _, dir := range corpora() {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real // WalkDir does not follow a symlinked root
		}
		var names []string
		filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(path, ".pdf") {
				rel, _ := filepath.Rel(dir, path)
				names = append(names, filepath.ToSlash(rel))
			}
			return nil
		})
		sort.Strings(names)
		if len(names) == 0 {
			t.Fatalf("no PDFs in %s", dir) // a corpus named but missing must not pass
		}
		for _, name := range names {
			t.Run(name, func(t *testing.T) {
				if why, ok := deviations[name]; ok {
					t.Skip(why)
				}
				raw, err := os.ReadFile(filepath.Join(dir, strings.TrimSuffix(name, ".pdf")+".tables.json"))
				if err != nil {
					t.Skip("no golden")
				}
				var golden []goldenPage
				if err := json.Unmarshal(raw, &golden); err != nil {
					t.Fatal(err)
				}
				got := pages(t, dir, name)
				if len(got) != len(golden) {
					t.Fatalf("%d pages, want %d", len(got), len(golden))
				}
				for pi, gp := range golden {
					page := got[pi]
					paths := ourPaths(page.Items, page.Y1)
					if len(paths) != len(gp.Paths) {
						t.Errorf("page %d: %d paths, want %d", pi+1, len(paths), len(gp.Paths))
					} else {
						for i, g := range gp.Paths {
							p := paths[i]
							if g[0] != p[0] || !near(g[1].(float64), p[1].(float64)) || !near(g[2].(float64), p[2].(float64)) ||
								!near(g[3].(float64), p[3].(float64)) || !near(g[4].(float64), p[4].(float64)) {
								t.Errorf("page %d path %d: %v, want %v", pi+1, i, p, g)
								break
							}
						}
					}
					tables := Find(page)
					if len(tables) != len(gp.Tables) {
						t.Errorf("page %d: %d tables, want %d", pi+1, len(tables), len(gp.Tables))
						continue
					}
					for ti, gt := range gp.Tables {
						tb := tables[ti]
						for k := range 4 {
							if !near(tb.BBox[k], gt.BBox[k]) {
								t.Errorf("page %d table %d: bbox %v, want %v", pi+1, ti, tb.BBox, gt.BBox)
								break
							}
						}
						if a, b := rowsString(tb.Rows), rowsString(gt.Rows); a != b {
							t.Errorf("page %d table %d rows:\n got %s\nwant %s", pi+1, ti, trunc(a), trunc(b))
						}
					}
				}
			})
		}
	}
}

func rowsString(rows [][]*string) string {
	var b strings.Builder
	for _, r := range rows {
		for _, c := range r {
			if c == nil {
				b.WriteString("<nil>")
			} else {
				fmt.Fprintf(&b, "%q", *c)
			}
			b.WriteString("|")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func trunc(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}
