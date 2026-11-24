package convert

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// vocab counts a document's words, plain and hyphenated, so a line-end
// hyphen can be judged by how the document spells the word elsewhere.
type vocab struct {
	words     map[string]int // "bitrate"
	compounds map[string]int // "bit-rate"
}

var wordRE = regexp.MustCompile(`\p{L}+(?:[-\x{2010}]\p{L}+)*`)

func newVocab() *vocab { return &vocab{words: map[string]int{}, compounds: map[string]int{}} }

func (v *vocab) add(text string) {
	for _, w := range wordRE.FindAllString(text, -1) {
		w = strings.ToLower(strings.ReplaceAll(w, "\u2010", "-"))
		if strings.Contains(w, "-") {
			v.compounds[w]++
		} else {
			v.words[w]++
		}
	}
}

const softHyphen = "\u00ad"

// dehyphenate rejoins words that typesetting split across lines within one
// block: a line ending in a hyphen, before a line starting with a letter.
// Whether the hyphen stays is up to the document:
//
//   - a soft hyphen (U+00AD) always goes;
//   - a word already hyphenated before the break keeps it ("state-of-the-" +
//     "art");
//   - otherwise it stays only if the document writes the hyphenated form
//     ("bit-rate") more often than the joined one ("bitrate"), so
//     typesetter breaks, by far the more common, lose it;
//   - before a capital letter, which may begin a name ("Addison-" +
//     "Wesley"), the line is joined only if the document writes the word one
//     way or the other elsewhere ("TraceMonkey").
//
// Soft hyphens elsewhere are dropped too: they are invisible break hints.
func dehyphenate(lines []string, v *vocab) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		cur := lines[i]
		for i+1 < len(lines) {
			merged, ok := joinHyphen(cur, lines[i+1], v)
			if !ok {
				break
			}
			cur = merged
			i++
		}
		out = append(out, strings.ReplaceAll(cur, softHyphen, ""))
	}
	return out
}

// joinHyphen joins line a, if it ends in a hyphen splitting a word, with b.
func joinHyphen(a, b string, v *vocab) (string, bool) {
	left := strings.TrimRight(a, " \t")
	h, hsize := utf8.DecodeLastRuneInString(left)
	if h != '-' && h != '\u2010' && h != '\u00ad' {
		return "", false
	}
	head := left[:len(left)-hsize]
	// The fragment before the hyphen: letters, perhaps joined by hyphens,
	// ending in a letter.
	start := len(head)
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(head[:start])
		if !unicode.IsLetter(r) && r != '-' && r != '\u2010' {
			break
		}
		start -= size
	}
	frag := strings.TrimLeft(head[start:], "-\u2010")
	if last, _ := utf8.DecodeLastRuneInString(frag); frag == "" || !unicode.IsLetter(last) {
		return "", false
	}
	rest := strings.TrimLeft(b, " \t")
	first, _ := utf8.DecodeRuneInString(rest)
	upper := unicode.IsUpper(first)
	if !unicode.IsLower(first) && !upper {
		return "", false
	}
	if h == '\u00ad' {
		return head + rest, true
	}
	end := strings.IndexFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) })
	if end < 0 {
		end = len(rest)
	}
	tail := rest[:end]
	compound := v.compounds[strings.ToLower(frag+"-"+tail)]
	joined := v.words[strings.ToLower(frag+tail)]
	if upper && compound == 0 && joined == 0 {
		// "Addison-" + "Wesley", or "Trace-" + "Monkey"? Without the
		// document's word for it, leave the line break alone.
		return "", false
	}
	keep := strings.ContainsAny(frag, "-\u2010") || compound > joined
	if keep {
		return head + string(h) + rest, true
	}
	return head + rest, true
}
