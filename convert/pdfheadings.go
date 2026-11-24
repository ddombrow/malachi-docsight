package convert

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// Heading detection marks a text box as a heading when it is set clearly
// larger than the document's body text. It is deliberately conservative:
// a missed heading leaves a plain paragraph, which reads fine, while a
// wrong one tells the model about structure that is not there.
const (
	headingRatio    = 1.2 // at least this much larger than body text
	headingMaxLines = 2   // headings wrap at most once
	headingMaxRunes = 120 // and are short
	bodyShare       = 0.4 // the body size must cover this share of the text
	sizeStep        = 0.5 // sizes within half a point are the same size
	maxLevels       = 3   // # to ###
)

// boxSize returns the size all of a box's visible characters share, rounded
// to sizeStep, or false if they differ (a heading is set in one size).
func boxSize(b *layout.TextBox) (float64, int, bool) {
	size, n := 0.0, 0
	for _, l := range b.Lines {
		for _, c := range l.Chars {
			if strings.TrimSpace(c.Text) == "" {
				continue
			}
			s := roundSize(c.Size)
			if n > 0 && s != size {
				return 0, 0, false
			}
			size = s
			n++
		}
	}
	return size, n, n > 0
}

func roundSize(s float64) float64 { return math.Round(s/sizeStep) * sizeStep }

// sizeHistogram counts visible characters by rounded size.
type sizeHistogram map[float64]int

func (h sizeHistogram) add(b *layout.TextBox) {
	for _, l := range b.Lines {
		for _, c := range l.Chars {
			if strings.TrimSpace(c.Text) != "" {
				h[roundSize(c.Size)]++
			}
		}
	}
}

// headingLevels decides the document's heading sizes from its size
// histogram and the sizes of its heading candidates: the body size is the
// most common one, and each candidate size well above it becomes a level,
// largest first. It returns nil when the document has no dominant body
// size, as slides and forms often do not.
func headingLevels(h sizeHistogram, candidates []float64) map[float64]int {
	total, body, bodyN := 0, 0.0, 0
	for s, n := range h {
		total += n
		if n > bodyN || n == bodyN && s < body {
			body, bodyN = s, n
		}
	}
	if total == 0 || float64(bodyN) < bodyShare*float64(total) {
		return nil
	}
	var sizes []float64
	for _, s := range candidates {
		if s >= body*headingRatio && !slices.Contains(sizes, s) {
			sizes = append(sizes, s)
		}
	}
	slices.SortFunc(sizes, func(a, b float64) int { return cmpFloat(b, a) })
	levels := map[float64]int{}
	for i, s := range sizes {
		levels[s] = min(i+1, maxLevels)
	}
	return levels
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// headingCandidate reports whether a box's text has a heading's shape: one
// or two short lines with letters, no unmapped glyphs, not a form label.
func headingCandidate(lines []string) bool {
	if len(lines) == 0 || len(lines) > headingMaxLines {
		return false
	}
	text := strings.TrimSpace(strings.Join(lines, " "))
	if text == "" || utf8.RuneCountInString(text) > headingMaxRunes {
		return false
	}
	letters := 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	// A colon at the end marks a form label ("Name:"), not a heading.
	return letters >= 2 && !strings.Contains(text, "(cid:") && !strings.HasSuffix(text, ":")
}

// runningText normalizes a box's text to recognize running headers and
// footers, which repeat on page after page with only numbers changing.
func runningText(lines []string) string {
	t := strings.ToLower(strings.Join(strings.Fields(strings.Join(lines, " ")), " "))
	return digitRun.ReplaceAllString(t, "0") // "Page 9" and "Page 10" match
}

var digitRun = regexp.MustCompile(`\p{Nd}+`)

// maxRepeats is how many pages may share a heading's text: more, and it is
// a running header or footer.
const maxRepeats = 2
