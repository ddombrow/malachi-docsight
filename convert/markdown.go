package convert

import (
	"fmt"
	"strings"
)

// maxMarkdown bounds the Markdown one table, or one workbook, may produce. A
// spreadsheet's cells can all share one long string, so a small file can
// ask for gigabytes; past this, rows and sheets are left out, with a note.
var maxMarkdown = 64 << 20 // a variable so tests can lower it

// mdTable renders rows as a GitHub-flavored Markdown table whose first row is
// the header. Short rows are padded so every row has as many cells as the
// widest.
func mdTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	if width == 0 {
		return ""
	}
	var b strings.Builder
	line := func(cells []string) {
		b.WriteString("|")
		for i := range width {
			c := ""
			if i < len(cells) {
				c = cell(cells[i])
			}
			b.WriteString(" " + c + " |")
		}
		b.WriteString("\n")
	}
	line(rows[0])
	b.WriteString("|")
	for range width {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for i, r := range rows[1:] {
		if b.Len() > maxMarkdown {
			fmt.Fprintf(&b, "\n[%d more rows not shown: the table is over %d MB.]\n", len(rows)-1-i, maxMarkdown>>20)
			break
		}
		line(r)
	}
	return b.String()
}

// workbookFull reports whether a workbook's sheets so far have reached
// maxMarkdown, and if so returns the note to end it with.
func workbookFull(blocks []string, left int) (string, bool) {
	n := 0
	for _, b := range blocks {
		n += len(b)
	}
	if n <= maxMarkdown {
		return "", false
	}
	return fmt.Sprintf("[%d more sheets not shown: the workbook is over %d MB.]", left, maxMarkdown>>20), true
}

// cell makes text safe inside one table cell: pipes escaped and line breaks
// kept as <br>, since a raw newline ends the row.
func cell(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "\n", "<br>")
}

// span is a stretch of inline text with one formatting.
type span struct {
	text         string
	bold, italic bool
	strike       bool
	link         string
}

// inline renders spans as Markdown, merging neighbors that share formatting
// so a word split across runs does not come out as **wo****rd**.
func inline(spans []span) string {
	var merged []span
	for _, s := range spans {
		if s.text == "" {
			continue
		}
		if n := len(merged); n > 0 {
			last := &merged[n-1]
			if last.bold == s.bold && last.italic == s.italic && last.strike == s.strike && last.link == s.link {
				last.text += s.text
				continue
			}
		}
		merged = append(merged, s)
	}
	var b strings.Builder
	for _, s := range merged {
		b.WriteString(format(s))
	}
	return b.String()
}

func format(s span) string {
	// Emphasis markers must hug the text, so surrounding spaces move outside.
	core := strings.TrimSpace(s.text)
	if core == "" {
		return s.text
	}
	lead := s.text[:strings.Index(s.text, core)]
	trail := s.text[len(lead)+len(core):]
	if s.strike {
		core = "~~" + core + "~~"
	}
	if s.italic {
		core = "*" + core + "*"
	}
	if s.bold {
		core = "**" + core + "**"
	}
	if s.link != "" {
		core = "[" + core + "](" + linkTarget(s.link) + ")"
	}
	return lead + core + trail
}

// linkTarget wraps a URL in angle brackets when it has characters that would
// end a Markdown link early.
func linkTarget(u string) string {
	if strings.ContainsAny(u, " ()<>") {
		return "<" + strings.ReplaceAll(u, ">", "%3E") + ">"
	}
	return u
}

// joinBlocks joins non-empty blocks with blank lines between them.
func joinBlocks(blocks []string) string {
	var kept []string
	for _, b := range blocks {
		if b = strings.TrimRight(b, "\n"); strings.TrimSpace(b) != "" {
			kept = append(kept, b)
		}
	}
	return strings.Join(kept, "\n\n")
}
