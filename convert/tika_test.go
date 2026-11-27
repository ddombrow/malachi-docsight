package convert

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// docsight is compared with Apache Tika, whose text is recorded by
// testdata/gen/tika.sh (OCR off). The comparison is of words, as a model
// reads them, not of layout: each word of Tika's text docsight lacks is
// put down to a reason, and only those with none count against it.
//
//   - fewer copies: docsight has the word, but Tika repeats it, as it does
//     embedded documents (twice) and running headers;
//   - split words: the word and the next or last make one of docsight's,
//     which Tika split at a change of style ("1st" as "1 st", for a
//     superscript); docsight's whole word is not extra either;
//   - repeated lines: the word is on a line Tika repeats, which docsight
//     leaves out on purpose (master slides, headers and footers, layout
//     placeholders);
//   - numbers: numbers are matched by value, so Tika's 545.23 (as Excel
//     shows it) is docsight's 545.233333333333 (as stored); one matching
//     no number docsight has is counted, but not as unexplained, since
//     display formats (dates, currencies) vary;
//   - unexplained: anything else, the candidates for text docsight misses.
//
// The other way, extra is docsight's words that Tika has nowhere: text
// docsight invents, or reads that Tika does not. Images' descriptions and
// LaTeX commands are left out of docsight's words, as Tika has neither.
// The document's title, which Tika prints first, is counted with them.

type tikaGap struct {
	tikaWords, oursWords             int // words, numbers aside
	matched, fewer, split, repeated  int
	unexplained                      int
	numbers, numbersUnmatched, extra int
	unexplainedWords, extraWords     map[string]int
}

func (g tikaGap) unexplainedRate() float64 { return rate(g.unexplained, g.tikaWords) }
func (g tikaGap) extraRate() float64       { return rate(g.extra, g.oursWords) }

func rate(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return float64(n) / float64(of)
}

func (g *tikaGap) add(o tikaGap) {
	g.tikaWords += o.tikaWords
	g.oursWords += o.oursWords
	g.matched += o.matched
	g.fewer += o.fewer
	g.split += o.split
	g.repeated += o.repeated
	g.unexplained += o.unexplained
	g.numbers += o.numbers
	g.numbersUnmatched += o.numbersUnmatched
	g.extra += o.extra
}

func (g tikaGap) String() string {
	return fmt.Sprintf("tika %d words: matched %d, fewer copies %d, split %d, repeated lines %d, unexplained %d (%.2f%%); "+
		"numbers %d, %d unmatched; docsight %d words, extra %d (%.2f%%)",
		g.tikaWords, g.matched, g.fewer, g.split, g.repeated, g.unexplained, 100*g.unexplainedRate(),
		g.numbers, g.numbersUnmatched, g.oursWords, g.extra, 100*g.extraRate())
}

func topWords(m map[string]int, n int) string {
	type wc struct {
		w string
		c int
	}
	var l []wc
	for w, c := range m {
		l = append(l, wc{w, c})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].c > l[j].c || l[i].c == l[j].c && l[i].w < l[j].w })
	var parts []string
	for _, x := range l[:min(n, len(l))] {
		parts = append(parts, fmt.Sprintf("%s×%d", x.w, x.c))
	}
	return strings.Join(parts, " ")
}

var (
	// Characters with no width, which split a word for a tokenizer but not
	// for a reader: Word's optional breaks, joiners, soft hyphens.
	invisible = strings.NewReplacer("\u200b", "", "\u200c", "", "\u200d", "", "\u2060", "", "\ufeff", "", "\u00ad", "")
	// A word: letters, marks, digits and underscores, with any decimal or
	// thousands parts of a number.
	tikaToken  = regexp.MustCompile(`[\p{L}\p{M}\p{N}_]+(?:[.,]\p{N}+)*`)
	tikaNumber = regexp.MustCompile(`^\p{Nd}{1,3}(?:,\p{Nd}{3})*(?:\.\p{Nd}+)?$|^\p{Nd}+(?:\.\p{Nd}+)?$`)

	// docsight's Markdown structure, which holds words of its own.
	mdComment      = regexp.MustCompile(`<!--.*?-->`)
	mdNotes        = regexp.MustCompile(`(?m)^### Notes:$`)
	mdImagePattern = regexp.MustCompile(`!\[[^\]]*\]\((?:<[^>]*>|[^)\s]*)\)`)
	mdLaTeX        = regexp.MustCompile(`\\[a-zA-Z]+`)
	mdEmbedded     = regexp.MustCompile(`(?m)^\*\*Embedded [^\n]*:\*\*$`)
	mdLinkTarget   = regexp.MustCompile(`\]\((?:<[^>]*>|[^)\s]*)\)`)
	mdFootnote     = regexp.MustCompile(`\[\^[^\]\s]+\]:?`)
	mdEscape       = regexp.MustCompile(`\\([\\` + "`" + `*_{}\[\]()#+\-.!|<>~])`)
	tikaSheet      = regexp.MustCompile(`(?m)^[ \t]*Sheet: `)
	tikaEmbedName  = regexp.MustCompile(`(?mi)^[ \t]*[\w.-]+\.(?:unknown|emf|wmf|png|jpe?g|gif|bmp|pict|tiff?|docx?|xlsx?|pptx?|bin|ole)[ \t]*$`)
)

// markdownWords strips docsight's Markdown to its text.
func markdownWords(md string) string {
	md = mdComment.ReplaceAllString(md, " ")
	md = mdImagePattern.ReplaceAllString(md, " ")
	md = mdLaTeX.ReplaceAllString(md, " ")
	md = mdEmbedded.ReplaceAllString(md, " ")
	md = mdLinkTarget.ReplaceAllString(md, "] ")
	md = mdFootnote.ReplaceAllString(md, " ")
	md = mdNotes.ReplaceAllString(md, " ")
	md = strings.ReplaceAll(md, "<br>", " ")
	// Emphasis can fall inside a word (**H**yper**T**ext): drop its
	// markers, but not escaped ones, before splitting words.
	md = strings.ReplaceAll(md, `\*`, "\x00")
	md = strings.NewReplacer("*", "", "~~", "").Replace(md)
	md = strings.ReplaceAll(md, "\x00", `\*`)
	return mdEscape.ReplaceAllString(md, "$1")
}

// tikaWords strips the labels Tika adds: "Sheet: " before a sheet's name,
// and the names of embedded files on lines of their own.
func tikaText(s string) string {
	s = tikaSheet.ReplaceAllString(s, "")
	return tikaEmbedName.ReplaceAllString(s, "")
}

type tikaNum struct {
	v        float64
	decimals int
	text     string
}

// tokens splits text into lower-cased words and numbers.
func tokens(s string) (map[string]int, []tikaNum) {
	words, nums, _ := tokenSeq(s)
	return words, nums
}

// tokenSeq is tokens, with every token in order as well.
func tokenSeq(s string) (map[string]int, []tikaNum, []string) {
	words := map[string]int{}
	var nums []tikaNum
	var seq []string
	for _, t := range tikaToken.FindAllString(invisible.Replace(s), -1) {
		seq = append(seq, strings.ToLower(t))
		if tikaNumber.MatchString(t) {
			plain := strings.ReplaceAll(t, ",", "")
			if v, err := strconv.ParseFloat(plain, 64); err == nil {
				d := 0
				if i := strings.IndexByte(plain, '.'); i >= 0 {
					d = len(plain) - i - 1
				}
				nums = append(nums, tikaNum{v, d, t})
				continue
			}
		}
		words[strings.ToLower(t)]++
	}
	return words, nums, seq
}

// scoreTika compares docsight's Markdown with Tika's text.
func scoreTika(md, tika string) tikaGap {
	tika = tikaText(invisible.Replace(tika))
	ours, ourNums := tokens(markdownWords(md))
	theirs, theirNums, seq := tokenSeq(tika)

	// Words Tika split: two tokens in a row making a word docsight has.
	// (Tika may have it whole elsewhere, as in the second copy it prints
	// of an embedded document.)
	splitPart, joined := map[string]bool{}, map[string]bool{}
	for i := 0; i+1 < len(seq); i++ {
		if w := seq[i] + seq[i+1]; ours[w] > 0 {
			splitPart[seq[i]], splitPart[seq[i+1]], joined[w] = true, true, true
		}
	}

	// Words on lines Tika repeats.
	lines := map[string]int{}
	for _, l := range strings.Split(tika, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines[l]++
		}
	}
	repeated := map[string]bool{}
	for l, n := range lines {
		if n >= 2 {
			w, _ := tokens(l)
			for x := range w {
				repeated[x] = true
			}
		}
	}

	g := tikaGap{unexplainedWords: map[string]int{}, extraWords: map[string]int{}}
	for w, n := range theirs {
		g.tikaWords += n
		have := ours[w]
		g.matched += min(n, have)
		missing := n - min(n, have)
		switch {
		case missing == 0:
		case have > 0:
			g.fewer += missing
		case splitPart[w]:
			g.split += missing
		case repeated[w]:
			g.repeated += missing
		default:
			g.unexplained += missing
			g.unexplainedWords[w] += missing
		}
	}
	for w, n := range ours {
		g.oursWords += n
		if theirs[w] == 0 && !joined[w] {
			g.extra += n
			g.extraWords[w] += n
		}
	}

	// Numbers, by value: Tika's, with d decimals, matches one of docsight's
	// that rounds to it. Each of docsight's is used once.
	g.numbers = len(theirNums)
	slices.SortFunc(ourNums, func(a, b tikaNum) int { return cmp.Compare(a.v, b.v) })
	used := make([]bool, len(ourNums))
	for _, t := range theirNums {
		if splitPart[t.text] {
			continue // part of a split word, like the 1 of "1 st"
		}
		tol := 0.5*math.Pow(10, -float64(t.decimals)) + 1e-9*math.Abs(t.v)
		i := sort.Search(len(ourNums), func(i int) bool { return ourNums[i].v >= t.v-tol })
		found := false
		for ; i < len(ourNums) && ourNums[i].v <= t.v+tol; i++ {
			if !used[i] {
				used[i], found = true, true
				break
			}
		}
		if !found {
			g.numbersUnmatched++
		}
	}
	return g
}

func TestScoreTika(t *testing.T) {
	for _, tc := range []struct {
		name, md, tika     string
		unexplained, extra int
		check              func(tikaGap) bool
	}{
		{"underscores are word characters", "Use GBA_U and `ID_MEASURE`.", "Use GBA_U and ID_MEASURE.", 0, 0, nil},
		{"zero-width breaks do not split words", "проекта", "про\u200bекта", 0, 0, nil},
		{"soft hyphens", "information", "infor\u00admation", 0, 0, nil},
		{"Markdown structure", "<!-- Slide number: 2 -->\n# Title\n\n### Notes:\n\n**Embedded Excel workbook:**\n\n| a | b |\n| --- | --- |\n" +
			"See [the site](<https://example.com/x y>) and ![a logo](logo.png)[^c1].\n\n[^c1]: A note\\_here.",
			"Title\nSheet: a b\nSee the site and.\nA note_here.\n_1017828965.unknown", 0, 0, nil},
		{"numbers match by display value", "545.233333333333 and 0.72115913676102 and 1234", "545.23 and 0.72 and 1,234", 0, 0,
			func(g tikaGap) bool { return g.numbers == 3 && g.numbersUnmatched == 0 }},
		{"a number docsight lacks", "x 12", "x 13", 0, 0, func(g tikaGap) bool { return g.numbersUnmatched == 1 }},
		{"repeated lines and fewer copies", "Body text\n\nEmbedded words", "Company Ltd\nBody text\nCompany Ltd\nEmbedded words\nEmbedded words", 0, 0,
			func(g tikaGap) bool { return g.repeated == 4 && g.fewer == 2 }},
		{"emphasis inside a word", "**H**yper**T**ext and 2 \\* 3", "HyperText and 2 3", 0, 0, nil},
		{"split words", "the 1st file, another", "the 1 st file, a nother", 0, 0,
			func(g tikaGap) bool { return g.split == 3 && g.numbersUnmatched == 0 }},
		{"images and LaTeX", "![A chart of sales](chart.png) $\\frac{a}{b}$", "a b", 0, 0, nil},
		{"a real miss and an invented word", "alpha beta", "alpha gamma", 1, 1,
			func(g tikaGap) bool { return g.unexplainedWords["gamma"] == 1 && g.extraWords["beta"] == 1 }},
	} {
		g := scoreTika(tc.md, tc.tika)
		if g.unexplained != tc.unexplained || g.extra != tc.extra || tc.check != nil && !tc.check(g) {
			t.Errorf("%s: %v\n  unexplained: %s\n  extra: %s", tc.name, g, topWords(g.unexplainedWords, 8), topWords(g.extraWords, 8))
		}
	}
}

// tikaFixtureDirs hold the files testdata/tika has Tika's text for.
var tikaFixtureDirs = []string{"testdata/poi", "testdata/markitdown", "testdata"}

// tikaLimits are the most unexplained and extra words a file may have, as
// fractions of Tika's words and of docsight's.
const tikaUnexplained, tikaExtra = 0.02, 0.02

// tikaCorpusLimits bound a corpus's totals, unexplained and extra, by the
// corpus folder's name; another folder gets the fixtures' limits. Each is
// what docsight measured on POI's folder at the pinned commit (fetch_poi.sh),
// with headroom, so a regression fails; tighten them as gaps close.
var tikaCorpusLimits = map[string][2]float64{
	// Measured 0.31% and 5.39%. Unexplained: one-off headers (left out on
	// purpose) and text in pictures. Extra: not yet characterized.
	"document": {0.005, 0.065},
	// Measured 2.55% and 18.67%. Unexplained: mostly objects embedded in
	// .pptx files (ppt/embeddings), which docsight does not yet convert,
	// and text in pictures. Extra: not yet characterized.
	"slideshow": {0.03, 0.20},
	// Measured 4.04% and 19.28%. Unexplained: mostly dates, which Tika
	// shows as the cell displays them (13.02.2018) and docsight as ISO
	// (2018-02-13); the scorer matches numbers by value but not yet dates.
	// Extra: not yet characterized.
	"spreadsheet": {0.05, 0.21},
}

// tikaExceptions are fixtures over those limits, each with its reason.
var tikaExceptions = map[string]string{
	"equations.docx": "Tika leaves out OMML equations; docsight writes them as LaTeX",
	"test_outlook_msg.msg": "the header fields are labelled differently: Tika lists Recipients, " +
		"docsight writes Date, Subject and Content",
}

// TestTika checks docsight against Tika's text for each fixture.
func TestTika(t *testing.T) {
	golds, _ := filepath.Glob("testdata/tika/*.txt")
	if len(golds) == 0 {
		t.Fatal("no Tika text in testdata/tika")
	}
	var total tikaGap
	for _, gold := range golds {
		name := strings.TrimSuffix(filepath.Base(gold), ".txt")
		var data []byte
		for _, dir := range tikaFixtureDirs {
			if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
				data = b
				break
			}
		}
		if data == nil {
			t.Errorf("%s: no fixture for %s", name, gold)
			continue
		}
		tika, _ := os.ReadFile(gold)
		res, err := Convert(context.Background(), Input{Name: name, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if err != nil {
			// Files docsight declines (encrypted ones) are checked elsewhere.
			t.Logf("%s: %v", name, err)
			continue
		}
		g := scoreTika(res.Title+"\n\n"+res.Markdown, string(tika))
		total.add(g)
		over := g.unexplainedRate() > tikaUnexplained || g.extraRate() > tikaExtra
		if reason, ok := tikaExceptions[name]; ok {
			if !over {
				t.Errorf("%s: within the limits now; drop its exception (%s)", name, reason)
			}
			continue
		}
		if over {
			t.Errorf("%s: %v\n  unexplained: %s\n  extra: %s", name, g,
				topWords(g.unexplainedWords, 12), topWords(g.extraWords, 12))
		}
	}
	t.Logf("all fixtures: %v", total)
}

// TestTikaCorpus compares every file in DOCSIGHT_TIKA_CORPUS with Tika's
// text in DOCSIGHT_TIKA_TEXT (written by testdata/gen/tika.sh), logging
// the totals and the files with the most unexplained words. No file may
// panic or be slow, and the totals must stay within tikaCorpusLimits,
// by folder (tikaCorpusLimits).
func TestTikaCorpus(t *testing.T) {
	dir, text := os.Getenv("DOCSIGHT_TIKA_CORPUS"), os.Getenv("DOCSIGHT_TIKA_TEXT")
	if dir == "" || text == "" {
		t.Skip("DOCSIGHT_TIKA_CORPUS and DOCSIGHT_TIKA_TEXT not set")
	}
	type file struct {
		name string
		g    tikaGap
	}
	var files []file
	var total tikaGap
	declined := 0
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		tika, err := os.ReadFile(filepath.Join(text, e.Name()+".txt"))
		if e.IsDir() || err != nil {
			continue
		}
		data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		start := time.Now()
		res, err := Convert(context.Background(), Input{Name: e.Name(), Reader: bytes.NewReader(data), Size: int64(len(data))})
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: took %s", e.Name(), d)
		}
		if err != nil {
			if strings.Contains(err.Error(), "malformed document") {
				t.Errorf("%s: panicked: %v", e.Name(), err)
			}
			declined++
			continue
		}
		g := scoreTika(res.Title+"\n\n"+res.Markdown, string(tika))
		total.add(g)
		files = append(files, file{e.Name(), g})
	}
	if len(files)+declined == 0 {
		t.Fatalf("no files in %s with Tika's text in %s", dir, text) // a corpus named but missing must not pass
	}
	sort.Slice(files, func(i, j int) bool { return files[i].g.unexplained > files[j].g.unexplained })
	t.Logf("%d files compared, %d declined by docsight", len(files), declined)
	t.Logf("total: %v", total)
	for _, f := range files[:min(15, len(files))] {
		t.Logf("%6d unexplained, %5d extra  %-40s %s", f.g.unexplained, f.g.extra, f.name, topWords(f.g.unexplainedWords, 6))
	}
	limits, ok := tikaCorpusLimits[filepath.Base(filepath.Clean(dir))]
	if !ok {
		limits = [2]float64{tikaUnexplained, tikaExtra}
	}
	if total.unexplainedRate() > limits[0] || total.extraRate() > limits[1] {
		t.Errorf("over the corpus limits (%.1f%% unexplained, %.1f%% extra): %v", 100*limits[0], 100*limits[1], total)
	}
}
