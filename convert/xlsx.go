package convert

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func convertXLSX(ctx context.Context, in Input) (Result, error) {
	p, err := openPkg(in)
	if err != nil {
		return Result{}, err
	}
	main := mainPart(p, "xl/workbook.xml")
	wb, err := p.xml(main)
	if err != nil {
		return Result{}, err
	}
	if wb == nil {
		return Result{}, fmt.Errorf("xlsx: missing %s", main)
	}
	rels, err := p.rels(main)
	if err != nil {
		return Result{}, err
	}
	x := &xlsx{date1904: isTrue(wb.path("workbook", "workbookPr").attr("date1904"))}
	for _, r := range rels {
		switch r.typ {
		case "sharedStrings":
			if x.strings, err = sharedStrings(p, r.target); err != nil {
				return Result{}, err
			}
		case "styles":
			if x.styles, err = cellStyles(p, r.target); err != nil {
				return Result{}, err
			}
		}
	}
	var blocks []string
	sheets := wb.all("sheet")
	for i, sh := range sheets {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if note, full := workbookFull(blocks, len(sheets)-i); full {
			blocks = append(blocks, note)
			break
		}
		r, ok := rels[sh.rid()]
		if !ok {
			continue
		}
		root, err := p.xml(r.target)
		if err != nil {
			return Result{}, err
		}
		md := "## " + sh.attr("name")
		if t := x.sheet(root.path("worksheet", "sheetData")); t != "" {
			md += "\n\n" + t
		}
		blocks = append(blocks, md)
	}
	return Result{Markdown: joinBlocks(blocks), Title: coreTitle(p)}, nil
}

func isTrue(s string) bool { return s == "1" || s == "true" }

type xlsx struct {
	strings  []string
	styles   map[int]numFmt // cellXfs index -> its number format
	date1904 bool
}

func (x *xlsx) sheet(data *node) string {
	var g sheetGrid
	nextRow := 0
	for _, row := range data.kids() {
		if row.name != "row" {
			continue
		}
		r := nextRow
		if n, err := strconv.Atoi(row.attr("r")); err == nil && n > 0 {
			r = n - 1
		}
		nextRow = r + 1
		nextCol := 0
		for _, c := range row.kids() {
			if c.name != "c" {
				continue
			}
			col := nextCol
			if ref := c.attr("r"); ref != "" {
				if n, ok := columnIndex(ref); ok {
					col = n
				}
			}
			nextCol = col + 1
			g.set(r, col, x.value(c))
		}
	}
	return g.table()
}

// sheetGrid collects a sheet's non-empty cells and renders them as a
// table spanning just the used columns, without empty rows.
type sheetGrid struct {
	grid           [][]string
	minCol, maxCol int
	used           bool
}

func (g *sheetGrid) set(r, col int, v string) {
	if v == "" || r < 0 || col < 0 || r > 1<<20 || col > 1<<14 {
		return
	}
	for len(g.grid) <= r {
		g.grid = append(g.grid, nil)
	}
	for len(g.grid[r]) <= col {
		g.grid[r] = append(g.grid[r], "")
	}
	g.grid[r][col] = v
	if !g.used {
		g.minCol, g.maxCol, g.used = col, col, true
	}
	g.minCol, g.maxCol = min(g.minCol, col), max(g.maxCol, col)
}

func (g *sheetGrid) table() string {
	if !g.used {
		return ""
	}
	var rows [][]string
	for _, cells := range g.grid {
		if len(cells) <= g.minCol || strings.Join(cells[g.minCol:], "") == "" {
			continue // empty row
		}
		row := make([]string, g.maxCol-g.minCol+1)
		copy(row, cells[g.minCol:])
		rows = append(rows, row)
	}
	return mdTable(rows)
}

func (x *xlsx) value(c *node) string {
	v := c.child("v").str()
	if f := strings.TrimSpace(c.child("f").str()); v == "" && f != "" {
		// A formula never calculated, as some generators write it, has no
		// cached value; its formula says more than an empty cell.
		return "=" + f
	}
	switch c.attr("t") {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || i < 0 || i >= len(x.strings) {
			return ""
		}
		return x.strings[i]
	case "inlineStr":
		return richText(c.child("is"))
	case "b":
		if strings.TrimSpace(v) == "1" {
			return "TRUE"
		}
		return "FALSE"
	case "str", "e", "d":
		return v
	}
	if v == "" {
		return ""
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return v
	}
	s, _ := strconv.Atoi(c.attr("s"))
	return x.styles[s].format(f, x.date1904)
}

// number prints a cell's value as Excel shows it by default: at most 15
// significant digits, so 0.1+0.2 stays 0.3.
func number(f float64) string {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'g', 15, 64), 64)
	return strconv.FormatFloat(r, 'f', -1, 64)
}

// excelDate renders a date serial number: days since 1899-12-30, or since
// 1904-01-01 in workbooks that use the 1904 date system.
func excelDate(serial float64, date1904 bool) string {
	base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if date1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if serial < 0 || serial > 2958465 { // past 9999-12-31: not a date
		return number(serial)
	}
	t := base.Add(time.Duration(math.Round(serial*86400)) * time.Second)
	switch {
	case serial < 1 && !date1904:
		return t.Format("15:04:05")
	case t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0:
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04:05")
}

// columnIndex reads the column of a cell reference such as "AB12".
func columnIndex(ref string) (int, bool) {
	n := 0
	i := 0
	for ; i < len(ref) && i < 4; i++ {
		ch := ref[i] | 0x20 // lower case
		if ch < 'a' || ch > 'z' {
			break
		}
		n = n*26 + int(ch-'a'+1)
	}
	return n - 1, i > 0
}

// richText reads a shared or inline string: plain <t>, or rich-text runs.
// Phonetic guides (<rPh>) are not part of the value.
func richText(si *node) string {
	var b strings.Builder
	for _, c := range si.kids() {
		switch c.name {
		case "t":
			b.WriteString(c.str())
		case "r":
			b.WriteString(c.child("t").str())
		}
	}
	return b.String()
}

func sharedStrings(p *pkg, part string) ([]string, error) {
	root, err := p.xml(part)
	if err != nil || root == nil {
		return nil, err
	}
	var out []string
	for _, si := range root.child("sst").kids() {
		if si.name == "si" {
			out = append(out, richText(si))
		}
	}
	return out, nil
}

// builtinDateFormats are the number formats Excel predefines for dates and
// times.
var builtinDateFormats = map[int]bool{
	14: true, 15: true, 16: true, 17: true, 18: true, 19: true, 20: true, 21: true, 22: true,
	27: true, 28: true, 29: true, 30: true, 31: true, 32: true, 33: true, 34: true, 35: true, 36: true,
	45: true, 46: true, 47: true, 50: true, 51: true, 52: true, 53: true, 54: true, 55: true, 56: true, 57: true, 58: true,
}

// literalInFormat matches the parts of a number format that print as-is
// rather than format the value: quoted text, escaped characters, and
// bracketed colors or conditions.
var literalInFormat = regexp.MustCompile(`"[^"]*"|\\.|\[[^\]]*\]`)

func isDateFormat(code string) bool {
	code = strings.ToLower(literalInFormat.ReplaceAllString(code, ""))
	return strings.ContainsAny(code, "dmyhs") && !strings.Contains(code, "general")
}

// cellStyles reads each cell style's number format.
func cellStyles(p *pkg, part string) (map[int]numFmt, error) {
	root, err := p.xml(part)
	if err != nil || root == nil {
		return nil, err
	}
	sheet := root.child("styleSheet")
	custom := map[int]numFmt{}
	for _, f := range sheet.child("numFmts").kids() {
		if id, err := strconv.Atoi(f.attr("numFmtId")); err == nil {
			custom[id] = parseNumFmt(f.attr("formatCode"))
		}
	}
	out := map[int]numFmt{}
	i := 0
	for _, xf := range sheet.child("cellXfs").kids() {
		if xf.name != "xf" {
			continue
		}
		id, _ := strconv.Atoi(xf.attr("numFmtId"))
		if nf, ok := custom[id]; ok {
			out[i] = nf
		} else {
			out[i] = builtinNumFmt(id)
		}
		i++
	}
	return out, nil
}
