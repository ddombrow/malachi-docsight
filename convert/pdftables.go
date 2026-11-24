package convert

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ddombrow/malachi-docsight/pdf/layout"
	"github.com/ddombrow/malachi-docsight/pdf/table"
)

// Ruled tables (cells drawn with lines) come from pdf/table, a port of
// pdfplumber's line-based table finder. Only drawn grids count: columns
// guessed from text alignment would be wrong too often to trust.

// pdfTable is a found table, rendered, with where it sits on the page.
type pdfTable struct {
	md                  string
	x0, top, x1, bottom float64 // y growing down, as pdf/table reports
}

// pageTables finds a page's ruled tables and removes the characters inside
// them from the page, so their text is not laid out a second time as
// paragraphs. Call it before layout analysis.
func pageTables(page *layout.Page) []pdfTable {
	var out []pdfTable
	h := page.Y1
	for _, t := range table.Find(page) {
		md := renderTable(t)
		if md == "" {
			continue // a grid with nothing in it
		}
		pt := pdfTable{md: md, x0: t.BBox[0], top: t.BBox[1], x1: t.BBox[2], bottom: t.BBox[3]}
		out = append(out, pt)
		// pdf/table puts a character in a cell by its center; do the same.
		inside := func(c *layout.Char) bool {
			cx, cy := (c.X0+c.X1)/2, h-(c.Y0+c.Y1)/2
			return cx >= pt.x0 && cx < pt.x1 && cy >= pt.top && cy < pt.bottom
		}
		page.Items = dropChars(page.Items, inside)
	}
	return out
}

func dropChars(items []layout.Item, drop func(*layout.Char) bool) []layout.Item {
	kept := items[:0]
	for _, it := range items {
		switch v := it.(type) {
		case *layout.Char:
			if drop(v) {
				continue
			}
		case *layout.Figure:
			v.Items = dropChars(v.Items, drop)
		}
		kept = append(kept, it)
	}
	return kept
}

// Acceptance rules. pdf/table reports every ruled grid, as pdfplumber
// does, and many grids are not tables: diagrams, frames around prose,
// boxed form fields. A grid is rendered as a table only when it looks like
// one; otherwise its text is laid out as paragraphs, like any other text.
const (
	minFilledCells  = 4
	maxAvgCellRunes = 60   // longer cells are prose, not data
	maxCellLines    = 12   // a cell this tall is a diagram or a text column
	minFill         = 0.25 // share of positions holding text
	maxGarbled      = 0.2  // share of cells with unmapped glyphs
	maxRotated      = 0.5  // share of characters not upright
	maxOverflow     = 0.05 // share of characters crossing their cell's sides
)

// renderTable renders a table as Markdown, its first row the header,
// without empty rows or columns, or returns "" when the grid does not read
// as a table.
func renderTable(t table.Table) string {
	if t.Chars == 0 || float64(t.Rotated) > maxRotated*float64(t.Chars) ||
		float64(t.Overflow) > maxOverflow*float64(t.Chars) {
		return ""
	}
	var rows [][]string
	for ri, r := range t.Rows {
		row := make([]string, len(r))
		empty := true
		for i, c := range r {
			if c != nil {
				row[i] = strings.TrimSpace(ligatures.Replace(cellText(t.Cells[ri][i])))
				empty = empty && row[i] == ""
			}
		}
		if !empty {
			rows = append(rows, row)
		}
	}
	rows = dropEmptyColumns(rows)
	if len(rows) < 2 || len(rows[0]) < 2 {
		return ""
	}
	filled, garbled, runes, positions := 0, 0, 0, 0
	for _, r := range rows {
		for _, c := range r {
			positions++
			if c == "" {
				continue
			}
			filled++
			runes += utf8.RuneCountInString(c)
			if strings.Contains(c, "(cid:") {
				garbled++
			}
			if strings.Count(c, "\n")+1 > maxCellLines {
				return ""
			}
		}
	}
	if filled < minFilledCells || float64(filled) < minFill*float64(positions) ||
		runes > maxAvgCellRunes*filled || float64(garbled) > maxGarbled*float64(filled) {
		return ""
	}
	var out [][]string
	for _, r := range rows {
		out = append(out, splitBand(r)...)
	}
	return strings.TrimRight(mdTable(out), "\n")
}

func dropEmptyColumns(rows [][]string) [][]string {
	if len(rows) == 0 {
		return rows
	}
	var keep []int
	for i := range rows[0] {
		for _, r := range rows {
			if i < len(r) && r[i] != "" {
				keep = append(keep, i)
				break
			}
		}
	}
	out := make([][]string, len(rows))
	for j, r := range rows {
		for _, i := range keep {
			out[j] = append(out[j], r[i])
		}
	}
	return out
}

// splitBand splits a row that is really several: forms often rule a line
// only every few rows, so one drawn row holds, say, five states and five
// counts per column, a line each. When every filled cell has the same
// number of lines (three or more), line k of each cell is row k. A header
// row, whose cells wrap unevenly, stays one row.
func splitBand(row []string) [][]string {
	n, filled := 0, 0
	for _, c := range row {
		if c == "" {
			continue
		}
		filled++
		k := strings.Count(c, "\n") + 1
		if n == 0 {
			n = k
		} else if k != n {
			return [][]string{row}
		}
	}
	if n < 3 || filled < 2 { // two equal lines happen by chance in a wrapped header
		return [][]string{row}
	}
	out := make([][]string, n)
	for k := range out {
		out[k] = make([]string, len(row))
	}
	for i, c := range row {
		if c == "" {
			continue
		}
		for k, line := range strings.Split(c, "\n") {
			out[k][i] = line
		}
	}
	return out
}

// placeTables puts tables among a page's blocks in reading order: each
// before the first text box that lies below its top and overlaps it
// horizontally, or at the end if none does.
func placeTables(blocks []pdfBlock, tables []pdfTable) []pdfBlock {
	for _, t := range tables {
		at := len(blocks)
		for i, b := range blocks {
			if b.box && b.top >= t.top && b.x0 < t.x1 && b.x1 > t.x0 {
				at = i
				break
			}
		}
		blk := pdfBlock{table: t.md, top: t.top, x0: t.x0, x1: t.x1}
		blocks = append(blocks[:at], append([]pdfBlock{blk}, blocks[at:]...)...)
	}
	return blocks
}

// cellText assembles a cell's characters into lines and words with
// pdfminer's word spacing, which scales with the type (a gap wider than a
// tenth of a character starts a word), rather than pdfplumber's fixed 3pt,
// which runs together the words of tightly set text.
func cellText(chars []table.Char) string {
	if len(chars) == 0 {
		return ""
	}
	lines := map[int][]table.Char{}
	var tops []float64
	for _, c := range chars {
		i := -1
		for j, t := range tops {
			if math.Abs(c.Top-t) <= 3 {
				i = j
				break
			}
		}
		if i < 0 {
			i = len(tops)
			tops = append(tops, c.Top)
		}
		lines[i] = append(lines[i], c)
	}
	order := make([]int, len(tops))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return tops[order[a]] < tops[order[b]] })
	var out []string
	for _, i := range order {
		line := lines[i]
		sort.SliceStable(line, func(a, b int) bool { return line[a].X0 < line[b].X0 })
		var b strings.Builder
		prevX1 := math.Inf(-1)
		for _, c := range line {
			w, h := c.X1-c.X0, c.Bottom-c.Top
			if strings.TrimSpace(c.Text) == "" {
				if b.Len() > 0 && !strings.HasSuffix(b.String(), " ") {
					b.WriteByte(' ')
				}
				prevX1 = c.X1
				continue
			}
			if b.Len() > 0 && !strings.HasSuffix(b.String(), " ") && prevX1 < c.X0-0.1*max(w, h) {
				b.WriteByte(' ')
			}
			b.WriteString(c.Text)
			prevX1 = c.X1
		}
		if l := strings.TrimSpace(b.String()); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
