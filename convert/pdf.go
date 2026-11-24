package convert

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ddombrow/malachi-docsight/pdf"
	"github.com/ddombrow/malachi-docsight/pdf/extract"
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// convertPDF lays out each page's text as pdfminer does, so the reading
// order and spacing match markitdown, and renders each text box as a
// paragraph under a marker for its page.
func convertPDF(ctx context.Context, in Input) (Result, error) {
	doc, err := pdf.Open(in.Reader, in.Size, in.Password)
	if errors.Is(err, pdf.ErrPassword) {
		if in.Password == "" {
			return Result{}, fmt.Errorf("pdf: %w", ErrPasswordRequired)
		}
		return Result{}, fmt.Errorf("pdf: %w", ErrWrongPassword)
	}
	if err != nil {
		return Result{}, err
	}
	ex := extract.New(doc)
	ex.Paths = true // ruled tables are found from the lines drawn
	// First lay out every page, keeping only its text, so the whole
	// document's vocabulary can judge line-end hyphens.
	var pages [][]pdfBlock
	words := newVocab()
	sizes := sizeHistogram{}
	for i, p := range doc.Pages() {
		// A page that fails partway (too many operators) keeps what it drew.
		page, _ := ex.Page(ctx, p, i+1)
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		tables := pageTables(page)
		layout.Analyze(page, layout.DefaultParams)
		blocks := placeTables(pageBlocks(page, sizes), tables)
		for _, blk := range blocks {
			for _, l := range blk.lines {
				words.add(l)
			}
		}
		pages = append(pages, blocks)
	}
	// Text repeated on many pages is a running header or footer, not a
	// heading, however large.
	onPages := map[string]map[int]bool{}
	for i, blocks := range pages {
		for _, blk := range blocks {
			if blk.size > 0 {
				k := runningText(blk.lines)
				if onPages[k] == nil {
					onPages[k] = map[int]bool{}
				}
				onPages[k][i] = true
			}
		}
	}
	var candidates []float64
	for _, blocks := range pages {
		for j := range blocks {
			blk := &blocks[j]
			if blk.size > 0 && len(onPages[runningText(blk.lines)]) > maxRepeats {
				blk.size = 0
			}
			if blk.size > 0 {
				candidates = append(candidates, blk.size)
			}
		}
	}
	levels := headingLevels(sizes, candidates)
	var b strings.Builder
	found := false
	for i, blocks := range pages {
		var paras []string
		for _, blk := range blocks {
			if blk.table != "" {
				paras = append(paras, blk.table)
				continue
			}
			if lvl := levels[blk.size]; lvl > 0 && blk.size > 0 {
				text := strings.Join(strings.Fields(strings.Join(blk.lines, " ")), " ")
				paras = append(paras, strings.Repeat("#", lvl)+" "+text)
				continue
			}
			lines := blk.lines
			if blk.box {
				lines = dehyphenate(lines, words)
			}
			paras = append(paras, strings.Join(lines, "\n"))
		}
		text := joinBlocks(paras)
		if strings.TrimSpace(text) != "" {
			found = true
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "<!-- Page %d -->\n%s", i+1, text)
	}
	if !found {
		return Result{}, fmt.Errorf("%w in PDF: it may be scanned and need OCR", ErrNoText)
	}
	return Result{Markdown: b.String(), Title: pdfTitle(doc)}, nil
}

// pdfBlock is a page's paragraph: a text box's lines, or the text of a
// figure (form XObject) as drawn.
type pdfBlock struct {
	lines []string
	box   bool
	// table is a rendered table, which takes the block's place as is.
	table string
	// Where the block sits, y growing down, for placing tables.
	top, x0, x1 float64
	// size is the font size a heading-shaped box is set in, or 0 when the
	// box cannot be a heading.
	size float64
}

// pageBlocks lists a laid-out page's blocks in reading order, with
// ligatures spelled out, and counts the sizes of its text.
func pageBlocks(page *layout.Page, sizes sizeHistogram) []pdfBlock {
	var blocks []pdfBlock
	var figure func(items []layout.Item) string
	figure = func(items []layout.Item) string {
		var s strings.Builder
		for _, it := range items {
			switch v := it.(type) {
			case *layout.Char:
				s.WriteString(v.Text)
			case *layout.Figure:
				s.WriteString(figure(v.Items))
			}
		}
		return s.String()
	}
	for _, it := range page.Items {
		switch v := it.(type) {
		case *layout.TextBox:
			text := ligatures.Replace(strings.TrimRight(v.Text(), "\n"))
			blk := pdfBlock{lines: strings.Split(text, "\n"), box: true, top: page.Y1 - v.Y1, x0: v.X0, x1: v.X1}
			sizes.add(v)
			if size, _, ok := boxSize(v); ok && headingCandidate(blk.lines) {
				blk.size = size
			}
			blocks = append(blocks, blk)
		case *layout.Figure:
			blocks = append(blocks, pdfBlock{lines: []string{ligatures.Replace(figure(v.Items))}})
		}
	}
	return blocks
}

// ligatures spells out the Latin ligatures typeset fonts draw as one
// glyph, as Unicode compatibility decomposition (NFKC) does, so "deﬁned"
// reads, and searches, as "defined". The pdf package keeps them, as
// pdfminer does; this is a Markdown concern.
var ligatures = strings.NewReplacer(
	"\ufb00", "ff", "\ufb01", "fi", "\ufb02", "fl", "\ufb03", "ffi",
	"\ufb04", "ffl", "\ufb05", "st", "\ufb06", "st",
)

func pdfTitle(doc *pdf.Document) string {
	info := doc.Dict(doc.Trailer()["Info"])
	s, _ := doc.Resolve(info["Title"]).(pdf.String)
	return strings.TrimSpace(decodePDFText(string(s)))
}

// decodePDFText decodes a PDF text string: UTF-16BE with a byte order mark,
// UTF-8 with one (PDF 2.0), or else PDFDocEncoding, close enough to Latin-1
// for titles.
func decodePDFText(s string) string {
	switch {
	case strings.HasPrefix(s, "\xfe\xff"):
		r := make([]rune, 0, len(s)/2)
		for i := 2; i+1 < len(s); i += 2 {
			r = append(r, rune(s[i])<<8|rune(s[i+1]))
		}
		return string(r)
	case strings.HasPrefix(s, "\xef\xbb\xbf"):
		return s[3:]
	}
	r := make([]rune, len(s))
	for i := range len(s) {
		r[i] = rune(s[i])
	}
	return string(r)
}
