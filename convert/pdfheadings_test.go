package convert

import (
	"os"
	"strings"
	"testing"
)

func TestPDFHeadings(t *testing.T) {
	data, err := os.ReadFile("../pdf/testdata/pdfminer/simple5.pdf")
	if err != nil {
		t.Fatal(err)
	}
	md := conv(t, "simple5.pdf", data).Markdown
	for _, want := range []string{"\n# Heading\n", "\n## Subheading\n", "\nLink to heading that is working with vim-pandoc.\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
}

func TestHeadingLevels(t *testing.T) {
	body := sizeHistogram{10: 900, 18: 40, 14: 30, 12: 20, 11: 10}
	levels := headingLevels(body, []float64{18, 14, 12, 11, 14, 24})
	// 11 is under 1.2 x 10; the rest rank by size, the fourth size and
	// beyond sharing the last level.
	want := map[float64]int{24: 1, 18: 2, 14: 3, 12: 3}
	if len(levels) != len(want) {
		t.Fatalf("levels = %v, want %v", levels, want)
	}
	for s, l := range want {
		if levels[s] != l {
			t.Errorf("size %v: level %d, want %d", s, levels[s], l)
		}
	}
	// No dominant body size (slides, forms): no headings at all.
	if l := headingLevels(sizeHistogram{10: 30, 12: 30, 14: 30, 20: 10}, []float64{20}); l != nil {
		t.Errorf("headings without a dominant body size: %v", l)
	}
}

func TestHeadingCandidate(t *testing.T) {
	for text, want := range map[string]bool{
		"2.1 Concepts":               true,
		"Introduction":               true,
		"A heading that wraps\nonce": true,
		"one\ntwo\nthree lines":      false,
		"Name:":                      false, // a form label
		"(cid:12)(cid:13) Title":     false, // unmapped glyphs
		"12.5":                       false, // no words
		strings.Repeat("long ", 30):  false,
	} {
		if got := headingCandidate(strings.Split(text, "\n")); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
	if runningText([]string{"Page 4 of  57"}) != runningText([]string{"Page 12 of 57"}) {
		t.Error("running footers with different numbers should match")
	}
}
