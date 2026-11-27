package extract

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
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

const corpusDir = "../testdata/pdfminer"

// corpora are the directories of PDFs with pdfminer goldens to check: the
// committed samples, and DOCSIGHT_PDF_CORPUS if set, a local corpus (such
// as pdf.js's) whose goldens gen_pdfminer.py recorded.
func corpora() []string {
	dirs := []string{corpusDir}
	if d := os.Getenv("DOCSIGHT_PDF_CORPUS"); d != "" {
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

// deviations lists goldens docsight deliberately does not match, and why.
// Most are files from the pdf.js corpus (see testdata/fetch_pdfjs.sh) where
// pdfminer departs from the PDF specification and docsight follows it, or
// where docsight reads text pdfminer cannot. pdf/README.md explains each
// kind; every entry here must name one.
var deviations = map[string]string{
	// The " operator moves to the next line before showing text (ISO
	// 32000-2 9.4.3); pdfminer does not move, so its later positions drift.
	"perf_text_office_nonembedded.pdf": `spec: " moves to the next line`,
	"perf_text_standard14.pdf":         `spec: " moves to the next line`,
	"perf_text_truetype.pdf":           `spec: " moves to the next line`,
	"perf_text_type3_bitmap.pdf":       `spec: " moves to the next line`,
	"perf_text_type3_vector.pdf":       `spec: " moves to the next line`,
	"ZapfDingbats.pdf":                 `spec: " moves to the next line`,
	// A hex string with an odd number of digits ends as if a 0 followed
	// (7.3.4.3); pdfminer reads the lone digit as the whole byte.
	"issue18645.pdf": "spec: odd final hex digit is followed by 0",
	// An unknown escape in a literal string drops only the backslash
	// (7.3.4.2); pdfminer drops the character after it too.
	"Test-plusminus.pdf": "spec: unknown escape keeps its character",
	// TrueType cmap format 4: pdfminer computes glyph addresses from the
	// start of idRangeOffset rather than the segment's own entry.
	"ThuluthFeatures.pdf": "pdfminer bug: cmap format 4 idRangeOffset",
	// A Type0 font whose descendant is null: docsight keeps decoding it as
	// two-byte Identity-H; pdfminer falls back to a one-byte font and
	// emits a spurious (cid:0) before each glyph.
	"issue12823.pdf": "Type0 font with a null descendant",
	// Numbers in exponent form (1e2), which pdf.js and Acrobat accept;
	// pdfminer reads the mantissa alone.
	"sci-notation.pdf": "numbers in exponent form",
	// Text docsight reads that pdfminer finds no page or no text in.
	"bug1978317.pdf":           "docsight reads text pdfminer cannot",
	"issue9418.pdf":            "docsight reads text pdfminer cannot",
	"prefilled_f1040.pdf":      "docsight reads text pdfminer cannot",
	"issue1293r.pdf":           "docsight reads text pdfminer cannot",
	"operator-in-TJ-array.pdf": "docsight reads text pdfminer cannot",
	// Damaged files where the two disagree on pages but neither finds text.
	"GHOSTSCRIPT-698804-1-fuzzed.pdf": "damaged; no text either way",
	"issue18986.pdf":                  "damaged; no text either way",
	"issue7229.pdf":                   "damaged; no text either way",
	"poppler-85140-0.pdf":             "damaged; no text either way",
	"REDHAT-1531897-0.pdf":            "damaged; no text either way",
	// A damaged file with two trailers: docsight takes the newest, whose
	// /Encrypt is bogus, and cannot open it; pdfminer's repair takes the
	// first, which has none.
	"issue15893_reduced.pdf": "repair takes the newest trailer",
}

// textDeviations are files whose characters match but whose laid-out text
// may not, and why.
var textDeviations = map[string]string{
	// A page of hundreds of identical label boxes: their order is decided
	// by ties, which pdfminer breaks by memory address. Its own output
	// differs by over 200 lines between pdf2txt and extract_text.
	"perf_text_labels.pdf": "box order decided by pdfminer's address-based ties",
}

func corpusFiles(t *testing.T, dir string) []string {
	t.Helper()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real // WalkDir does not follow a symlinked root
	}
	var files []string
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".pdf") {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatalf("no PDFs in %s", dir) // a corpus named but missing must not pass
	}
	return files
}

// pages extracts every page of a corpus file.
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
	e := New(doc)
	var out []*layout.Page
	for i, p := range doc.Pages() {
		lp, err := e.Page(context.Background(), p, i+1)
		if err != nil {
			t.Fatalf("page %d: %v", i+1, err)
		}
		out = append(out, lp)
	}
	return out
}

// flatChars lists a page's characters in drawing order, figures included.
func flatChars(items []layout.Item) []*layout.Char {
	var out []*layout.Char
	for _, it := range items {
		switch v := it.(type) {
		case *layout.Char:
			out = append(out, v)
		case *layout.Figure:
			out = append(out, flatChars(v.Items)...)
		}
	}
	return out
}

func near(a, b float64) bool { return math.Abs(a-b) <= 0.011 }

// pyName reads a golden font name: text, or the repr of Python bytes
// (b'...') for a name that is not UTF-8.
func pyName(v any) string {
	s, _ := v.(string)
	if !strings.HasPrefix(s, "b'") && !strings.HasPrefix(s, `b"`) {
		return s
	}
	s = s[2 : len(s)-1]
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			out = append(out, s[i])
			continue
		}
		i++
		switch s[i] {
		case 'x':
			var b byte
			fmt.Sscanf(s[i+1:i+3], "%02x", &b)
			out = append(out, b)
			i += 2
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}

// TestGoldenChars checks every character against pdfminer's: text, box,
// font and size. It reports the first few differences per file.
func TestGoldenChars(t *testing.T) {
	for _, dir := range corpora() {
		for _, name := range corpusFiles(t, dir) {
			goldenChars(t, dir, name)
		}
	}
}

func goldenChars(t *testing.T, corpusDir, name string) {
	t.Run(name, func(t *testing.T) {
		if why, ok := deviations[name]; ok {
			t.Skip(why)
		}
		stem := filepath.Join(corpusDir, strings.TrimSuffix(name, ".pdf"))
		raw, err := os.ReadFile(stem + ".chars.json")
		if err != nil {
			t.Skip("no golden: pdfminer could not read it")
		}
		var golden [][][]any
		if err := json.Unmarshal(raw, &golden); err != nil {
			t.Fatal(err)
		}
		got := pages(t, corpusDir, name)
		if len(got) != len(golden) {
			t.Fatalf("%d pages, want %d", len(got), len(golden))
		}
		var diffs []string
		total, bad := 0, 0
		for pi, gp := range golden {
			chars := flatChars(got[pi].Items)
			if len(chars) != len(gp) {
				diffs = append(diffs, fmt.Sprintf("page %d: %d chars, want %d", pi+1, len(chars), len(gp)))
			}
			for i := range min(len(chars), len(gp)) {
				total++
				g, c := gp[i], chars[i]
				want := fmt.Sprintf("%q [%.2f %.2f %.2f %.2f] %q %.2f", g[0], g[1], g[2], g[3], g[4], pyName(g[5]), g[6])
				have := fmt.Sprintf("%q [%.2f %.2f %.2f %.2f] %q %.2f", c.Text, c.X0, c.Y0, c.X1, c.Y1, c.Font, c.Size)
				ok := g[0] == c.Text && near(g[1].(float64), c.X0) && near(g[2].(float64), c.Y0) &&
					near(g[3].(float64), c.X1) && near(g[4].(float64), c.Y1) && pyName(g[5]) == c.Font &&
					near(g[6].(float64), c.Size)
				if !ok {
					bad++
					if len(diffs) < 5 {
						diffs = append(diffs, fmt.Sprintf("page %d char %d:\n   got %s\n  want %s", pi+1, i, have, want))
					}
				}
			}
		}
		if len(diffs) > 0 {
			t.Errorf("%d of %d chars differ\n%s", bad, total, strings.Join(diffs, "\n"))
		}
	})
}

// TestGoldenText checks the laid-out text against pdfminer's extract_text.
func TestGoldenText(t *testing.T) {
	for _, dir := range corpora() {
		for _, name := range corpusFiles(t, dir) {
			goldenText(t, dir, name)
		}
	}
}

func goldenText(t *testing.T, corpusDir, name string) {
	t.Run(name, func(t *testing.T) {
		if why, ok := deviations[name]; ok {
			t.Skip(why)
		}
		if why, ok := textDeviations[name]; ok {
			t.Skip(why)
		}
		want, err := os.ReadFile(filepath.Join(corpusDir, strings.TrimSuffix(name, ".pdf")+".txt"))
		if err != nil {
			t.Skip("no golden: pdfminer could not read it")
		}
		var b strings.Builder
		for _, p := range pages(t, corpusDir, name) {
			layout.Analyze(p, layout.DefaultParams)
			b.WriteString(layout.Text(p))
		}
		got := b.String()
		if got == string(want) {
			return
		}
		if moved, ok := tieMoves(got, string(want)); ok {
			// pdfminer orders boxes at exactly equal distances by memory
			// address, so its own output varies from run to run there.
			t.Logf("same lines, %d in a different order (pdfminer's tie-breaking)", moved)
			return
		}
		t.Errorf("text differs:\n%s", firstDiff(got, string(want)))
	})
}

// tieMoves reports whether got and want have the same lines with only a few
// (at most 1%, and at least 4 allowed) out of place, and how many.
func tieMoves(got, want string) (int, bool) {
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	if len(gl) != len(wl) {
		return 0, false
	}
	count := map[string]int{}
	moved := 0
	for i := range gl {
		count[gl[i]]++
		count[wl[i]]--
		if gl[i] != wl[i] {
			moved++
		}
	}
	for _, c := range count {
		if c != 0 {
			return 0, false
		}
	}
	return moved, moved <= max(4, len(wl)/100)
}

func firstDiff(got, want string) string {
	gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range max(len(gl), len(wl)) {
		var g, w string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		if g != w {
			return fmt.Sprintf("line %d (of %d, want %d):\n   got %q\n  want %q", i+1, len(gl), len(wl), g, w)
		}
	}
	return "(same lines; differs in line endings)"
}
