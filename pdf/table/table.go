// Package table finds ruled tables on a PDF page: tables whose cells are
// drawn with lines or rectangles. It is a port of pdfplumber's TableFinder
// with its default settings (the "lines" strategy for both axes), after
// Anssi Nurminen's thesis and Tabula: edges from the page's lines,
// rectangles and curves are snapped and joined, their intersections give
// cells, and cells sharing corners form tables.
//
// It deliberately does not port pdfplumber's "text" strategy, which guesses
// columns from word alignment: a table only comes from lines actually
// drawn on the page.
//
// Coordinates here are pdfplumber's: page-relative, y growing downward.
package table

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// Default settings, as pdfplumber's TableSettings.
const (
	snapTolerance         = 3.0
	joinTolerance         = 3.0
	edgeMinLength         = 3.0
	edgeMinPrefilter      = 1.0
	intersectionTolerance = 3.0
	textTolerance         = 3.0
	// maxIntersections bounds the work on pages of dense vector art (maps,
	// charts), where cell finding grows quadratically. pdfplumber has no
	// such bound; past it, such a page has no tables.
	maxIntersections = 20000
)

// BBox is x0, top, x1, bottom.
type BBox [4]float64

// Table is a found table: its box, and its rows of cells. A nil cell is a
// position no cell covers (part of a merged cell).
type Table struct {
	BBox BBox
	Rows [][]*string
	// Cells holds each cell's characters, parallel to Rows, for callers
	// that assemble cell text their own way.
	Cells [][][]Char
	// Chars counts the characters in the table's cells; Rotated, those not
	// upright; Overflow, those reaching more than a point past their
	// cell's left or right side, as text running across ruled lines does.
	// They help judge whether a grid reads as a table.
	Chars, Rotated, Overflow int
}

// Char is a character as table extraction sees it.
type Char struct {
	X0, X1, Top, Bottom float64
	Text                string
	Upright             bool
}

type edge struct {
	x0, x1, top, bottom float64
	orient              byte // 'h', 'v', or 0 for a diagonal segment
}

func (e edge) length() float64 {
	if e.orient == 'v' {
		return e.bottom - e.top
	}
	return e.x1 - e.x0
}

// Find returns a page's ruled tables, in order of their top-left cell. The
// page must have been extracted with paths recorded, and not yet laid out.
func Find(page *layout.Page) []Table {
	h := page.Y1 // page height: y flips around it
	var chars []Char
	var edges []edge
	var walk func(items []layout.Item)
	walk = func(items []layout.Item) {
		for _, it := range items {
			switch v := it.(type) {
			case *layout.Char:
				chars = append(chars, Char{X0: v.X0, X1: v.X1, Top: h - v.Y1, Bottom: h - v.Y0, Text: v.Text, Upright: v.Upright})
			case *layout.Path:
				edges = append(edges, pathEdges(v, h)...)
			case *layout.Figure:
				walk(v.Items)
			}
		}
	}
	walk(page.Items)
	return findTables(chars, edges)
}

// pathEdges turns a path into edges as pdfplumber's obj_to_edges does.
func pathEdges(p *layout.Path, h float64) []edge {
	top, bottom := h-p.Y1, h-p.Y0
	switch p.Kind {
	case layout.PathLine:
		e := edge{x0: p.X0, x1: p.X1, top: top, bottom: bottom, orient: 'v'}
		if top == bottom {
			e.orient = 'h'
		}
		return []edge{e}
	case layout.PathRect:
		return []edge{
			{x0: p.X0, x1: p.X1, top: top, bottom: top, orient: 'h'},
			{x0: p.X0, x1: p.X1, top: bottom, bottom: bottom, orient: 'h'},
			{x0: p.X0, x1: p.X0, top: top, bottom: bottom, orient: 'v'},
			{x0: p.X1, x1: p.X1, top: top, bottom: bottom, orient: 'v'},
		}
	}
	var out []edge
	for i := 0; i+1 < len(p.Pts); i++ {
		a, b := p.Pts[i], p.Pts[i+1]
		ay, by := h-a.Y, h-b.Y
		e := edge{x0: min(a.X, b.X), x1: max(a.X, b.X), top: min(ay, by), bottom: max(ay, by)}
		switch {
		case a.X == b.X:
			e.orient = 'v'
		case ay == by:
			e.orient = 'h'
		}
		out = append(out, e)
	}
	return out
}

func findTables(chars []Char, all []edge) []Table {
	var v, hz []edge
	for _, e := range all {
		if e.orient == 'v' && e.length() >= edgeMinPrefilter {
			v = append(v, e)
		} else if e.orient == 'h' && e.length() >= edgeMinPrefilter {
			hz = append(hz, e)
		}
	}
	edges := mergeEdges(append(v, hz...))
	kept := edges[:0]
	for _, e := range edges {
		if e.length() >= edgeMinLength {
			kept = append(kept, e)
		}
	}
	inter := intersections(kept)
	if inter == nil {
		return nil
	}
	cells := intersectionsToCells(inter)
	var out []Table
	for _, group := range cellsToTables(cells) {
		out = append(out, extractTable(group, chars))
	}
	return out
}

// cluster groups values whose sorted neighbors are within tol of each
// other (a chain), returning each value's cluster index, as pdfplumber's
// make_cluster_dict.
func cluster(values []float64, tol float64) map[float64]int {
	uniq := slices.Clone(values)
	slices.Sort(uniq)
	uniq = slices.Compact(uniq)
	out := make(map[float64]int, len(uniq))
	idx := 0
	for i, x := range uniq {
		if i > 0 && x > uniq[i-1]+tol {
			idx++
		}
		out[x] = idx
	}
	return out
}

// clusterBy is pdfplumber's cluster_objects: items grouped by the cluster
// of their key, clusters in key order, items in their original order.
func clusterBy[T any](items []T, key func(T) float64, tol float64) [][]T {
	keys := make([]float64, len(items))
	for i, it := range items {
		keys[i] = key(it)
	}
	ids := cluster(keys, tol)
	type tagged struct {
		item T
		id   int
	}
	ts := make([]tagged, len(items))
	for i, it := range items {
		ts[i] = tagged{it, ids[keys[i]]}
	}
	slices.SortStableFunc(ts, func(a, b tagged) int { return a.id - b.id })
	var out [][]T
	for i, t := range ts {
		if i == 0 || t.id != ts[i-1].id {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], t.item)
	}
	return out
}

// mergeEdges snaps edges within snapTolerance of each other to their
// average position, then joins collinear edges that touch or nearly do.
func mergeEdges(edges []edge) []edge {
	var v, h []edge
	for _, e := range edges {
		if e.orient == 'v' {
			v = append(v, e)
		} else {
			h = append(h, e)
		}
	}
	var snapped []edge
	for _, c := range clusterBy(v, func(e edge) float64 { return e.x0 }, snapTolerance) {
		avg := 0.0
		for _, e := range c {
			avg += e.x0
		}
		avg /= float64(len(c))
		for _, e := range c {
			d := avg - e.x0
			e.x0, e.x1 = e.x0+d, e.x1+d
			snapped = append(snapped, e)
		}
	}
	for _, c := range clusterBy(h, func(e edge) float64 { return e.top }, snapTolerance) {
		avg := 0.0
		for _, e := range c {
			avg += e.top
		}
		avg /= float64(len(c))
		for _, e := range c {
			d := avg - e.top
			e.top, e.bottom = e.top+d, e.bottom+d
			snapped = append(snapped, e)
		}
	}
	// Group by orientation ("h" before "v") and position, in that order.
	key := func(e edge) (byte, float64) {
		if e.orient == 'h' {
			return 'h', e.top
		}
		return 'v', e.x0
	}
	slices.SortStableFunc(snapped, func(a, b edge) int {
		ao, ap := key(a)
		bo, bp := key(b)
		if ao != bo {
			return int(ao) - int(bo)
		}
		return cmp(ap, bp)
	})
	var out []edge
	for i := 0; i < len(snapped); {
		j := i
		o, p := key(snapped[i])
		for j < len(snapped) {
			o2, p2 := key(snapped[j])
			if o2 != o || p2 != p {
				break
			}
			j++
		}
		out = append(out, joinGroup(snapped[i:j], o)...)
		i = j
	}
	return out
}

func cmp(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// joinGroup joins edges along one line that overlap or lie within
// joinTolerance of each other.
func joinGroup(group []edge, orient byte) []edge {
	lo := func(e edge) float64 {
		if orient == 'h' {
			return e.x0
		}
		return e.top
	}
	hi := func(e edge) float64 {
		if orient == 'h' {
			return e.x1
		}
		return e.bottom
	}
	sorted := slices.Clone(group)
	slices.SortStableFunc(sorted, func(a, b edge) int { return cmp(lo(a), lo(b)) })
	joined := []edge{sorted[0]}
	for _, e := range sorted[1:] {
		last := &joined[len(joined)-1]
		if lo(e) <= hi(*last)+joinTolerance {
			if hi(e) > hi(*last) {
				if orient == 'h' {
					last.x1 = e.x1
				} else {
					last.bottom = e.bottom
				}
			}
		} else {
			joined = append(joined, e)
		}
	}
	return joined
}

type point struct{ x, y float64 }

type bbox struct{ x0, top, x1, bottom float64 }

func (e edge) box() bbox { return bbox{e.x0, e.top, e.x1, e.bottom} }

// intersections maps each point where a vertical and a horizontal edge
// cross (within intersectionTolerance) to the edges through it.
func intersections(edges []edge) map[point][2]map[bbox]bool {
	var v, h []edge
	for _, e := range edges {
		if e.orient == 'v' {
			v = append(v, e)
		} else if e.orient == 'h' {
			h = append(h, e)
		}
	}
	slices.SortStableFunc(v, func(a, b edge) int {
		if c := cmp(a.x0, b.x0); c != 0 {
			return c
		}
		return cmp(a.top, b.top)
	})
	slices.SortStableFunc(h, func(a, b edge) int {
		if c := cmp(a.top, b.top); c != 0 {
			return c
		}
		return cmp(a.x0, b.x0)
	})
	out := map[point][2]map[bbox]bool{}
	tol := intersectionTolerance
	for _, ve := range v {
		for _, he := range h {
			if ve.top <= he.top+tol && ve.bottom >= he.top-tol && ve.x0 >= he.x0-tol && ve.x0 <= he.x1+tol {
				p := point{ve.x0, he.top}
				sets, ok := out[p]
				if !ok {
					if len(out) >= maxIntersections {
						return nil
					}
					sets = [2]map[bbox]bool{{}, {}}
					out[p] = sets
				}
				sets[0][ve.box()] = true
				sets[1][he.box()] = true
			}
		}
	}
	return out
}

// intersectionsToCells finds, from each intersection, the smallest cell it
// is the top-left corner of: the nearest points below and to the right
// connected to it by edges, closed by a fourth intersection.
func intersectionsToCells(inter map[point][2]map[bbox]bool) []bbox {
	connects := func(a, b point) bool {
		share := func(x, y map[bbox]bool) bool {
			for k := range x {
				if y[k] {
					return true
				}
			}
			return false
		}
		if a.x == b.x && share(inter[a][0], inter[b][0]) {
			return true
		}
		return a.y == b.y && share(inter[a][1], inter[b][1])
	}
	points := make([]point, 0, len(inter))
	for p := range inter {
		points = append(points, p)
	}
	slices.SortFunc(points, func(a, b point) int {
		if c := cmp(a.x, b.x); c != 0 {
			return c
		}
		return cmp(a.y, b.y)
	})
	var cells []bbox
	for i, pt := range points {
		rest := points[i+1:]
		found := false
		for _, below := range rest {
			if below.x != pt.x || !connects(pt, below) {
				continue
			}
			for _, right := range rest {
				if right.y != pt.y || !connects(pt, right) {
					continue
				}
				br := point{right.x, below.y}
				if _, ok := inter[br]; ok && connects(br, right) && connects(br, below) {
					cells = append(cells, bbox{pt.x, pt.y, br.x, br.y})
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}
	return cells
}

// cellsToTables groups cells that share corners into tables, sorted by
// their top-left cell, dropping single cells (a box is not a table).
func cellsToTables(cells []bbox) [][]bbox {
	corners := func(c bbox) [4]point {
		return [4]point{{c.x0, c.top}, {c.x0, c.bottom}, {c.x1, c.top}, {c.x1, c.bottom}}
	}
	remaining := slices.Clone(cells)
	current := map[point]bool{}
	var cur []bbox
	var tables [][]bbox
	for len(remaining) > 0 {
		before := len(cur)
		var keep []bbox
		for _, c := range remaining {
			cs := corners(c)
			take := len(cur) == 0
			if !take {
				for _, p := range cs {
					if current[p] {
						take = true
						break
					}
				}
			}
			if take {
				for _, p := range cs {
					current[p] = true
				}
				cur = append(cur, c)
			} else {
				keep = append(keep, c)
			}
		}
		remaining = keep
		if len(cur) == before {
			tables = append(tables, cur)
			cur, current = nil, map[point]bool{}
		}
	}
	if len(cur) > 0 {
		tables = append(tables, cur)
	}
	first := func(t []bbox) (float64, float64) {
		top, x0 := math.Inf(1), math.Inf(1)
		for _, c := range t {
			if c.top < top || c.top == top && c.x0 < x0 {
				top, x0 = c.top, c.x0
			}
		}
		return top, x0
	}
	slices.SortStableFunc(tables, func(a, b []bbox) int {
		at, ax := first(a)
		bt, bx := first(b)
		if c := cmp(at, bt); c != 0 {
			return c
		}
		return cmp(ax, bx)
	})
	var out [][]bbox
	for _, t := range tables {
		if len(t) > 1 {
			out = append(out, t)
		}
	}
	return out
}

// extractTable lays a table's cells out in rows and columns and reads
// each cell's text.
func extractTable(cells []bbox, chars []Char) Table {
	t := Table{BBox: BBox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}}
	for _, c := range cells {
		t.BBox = BBox{min(t.BBox[0], c.x0), min(t.BBox[1], c.top), max(t.BBox[2], c.x1), max(t.BBox[3], c.bottom)}
	}
	sorted := slices.Clone(cells)
	slices.SortStableFunc(sorted, func(a, b bbox) int {
		if c := cmp(a.top, b.top); c != 0 {
			return c
		}
		return cmp(a.x0, b.x0)
	})
	var xs []float64
	for _, c := range cells {
		xs = append(xs, c.x0)
	}
	slices.Sort(xs)
	xs = slices.Compact(xs)
	in := func(ch Char, b bbox) bool {
		vm, hm := (ch.Top+ch.Bottom)/2, (ch.X0+ch.X1)/2
		return hm >= b.x0 && hm < b.x1 && vm >= b.top && vm < b.bottom
	}
	for i := 0; i < len(sorted); {
		j := i
		for j < len(sorted) && sorted[j].top == sorted[i].top {
			j++
		}
		byX := map[float64]bbox{}
		rowBox := bbox{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
		for _, c := range sorted[i:j] {
			byX[c.x0] = c // a later cell at the same x replaces an earlier one
		}
		for _, c := range byX {
			rowBox = bbox{min(rowBox.x0, c.x0), min(rowBox.top, c.top), max(rowBox.x1, c.x1), max(rowBox.bottom, c.bottom)}
		}
		var rowChars []Char
		for _, ch := range chars {
			if in(ch, rowBox) {
				rowChars = append(rowChars, ch)
			}
		}
		row := make([]*string, len(xs))
		rowCells := make([][]Char, len(xs))
		for k, x := range xs {
			c, ok := byX[x]
			if !ok {
				continue
			}
			var cc []Char
			for _, ch := range rowChars {
				if in(ch, c) {
					cc = append(cc, ch)
					t.Chars++
					if !ch.Upright {
						t.Rotated++
					}
					if ch.X0 < c.x0-1 || ch.X1 > c.x1+1 {
						t.Overflow++
					}
				}
			}
			s := ExtractText(cc)
			row[k] = &s
			rowCells[k] = cc
		}
		t.Rows = append(t.Rows, row)
		t.Cells = append(t.Cells, rowCells)
		i = j
	}
	return t
}

var ligatures = map[string]string{"ﬀ": "ff", "ﬃ": "ffi", "ﬄ": "ffl", "ﬁ": "fi", "ﬂ": "fl", "ﬆ": "st", "ﬅ": "st"}

type word struct {
	text      string
	x0, top   float64
	direction string
}

// ExtractText is pdfplumber's extract_text with default settings: chars
// grouped into words, words into lines, lines joined with newlines.
func ExtractText(chars []Char) string {
	if len(chars) == 0 {
		return ""
	}
	var words []word
	// Consecutive runs of upright, then rotated, characters.
	for i := 0; i < len(chars); {
		j := i
		for j < len(chars) && chars[j].Upright == chars[i].Upright {
			j++
		}
		words = append(words, toWords(chars[i:j])...)
		i = j
	}
	var lines []string
	for _, line := range clusterBy(words, func(w word) float64 { return w.top }, textTolerance) {
		var ws []string
		for _, w := range line {
			ws = append(ws, w.text)
		}
		lines = append(lines, strings.Join(ws, " "))
	}
	return strings.Join(lines, "\n")
}

// toWords splits characters of one orientation into lines, then words.
func toWords(chars []Char) []word {
	upright := chars[0].Upright
	// Upright text: lines top to bottom, characters left to right.
	// Rotated: lines left to right, characters top to bottom.
	lineKey := func(c Char) float64 { return c.Top }
	dir := "ltr"
	if !upright {
		lineKey = func(c Char) float64 { return c.X0 }
		dir = "ttb"
	}
	var out []word
	for _, line := range clusterBy(chars, lineKey, textTolerance) {
		if upright {
			slices.SortStableFunc(line, func(a, b Char) int { return cmp(a.X0, b.X0) })
		} else {
			slices.SortStableFunc(line, func(a, b Char) int {
				if c := cmp(a.Top, b.Top); c != 0 {
					return c
				}
				return cmp(a.Bottom, b.Bottom)
			})
		}
		var cur []Char
		flush := func() {
			if len(cur) == 0 {
				return
			}
			var b strings.Builder
			x0, top := math.Inf(1), math.Inf(1)
			for _, c := range cur {
				if l, ok := ligatures[c.Text]; ok {
					b.WriteString(l)
				} else {
					b.WriteString(c.Text)
				}
				x0, top = min(x0, c.X0), min(top, c.Top)
			}
			out = append(out, word{text: b.String(), x0: x0, top: top, direction: dir})
			cur = nil
		}
		for _, c := range line {
			if isSpace(c.Text) {
				flush()
				continue
			}
			if len(cur) > 0 && newWord(cur[len(cur)-1], c, dir) {
				flush()
			}
			cur = append(cur, c)
		}
		flush()
	}
	return out
}

// newWord is pdfplumber's char_begins_new_word for its default
// tolerances.
func newWord(prev, cur Char, dir string) bool {
	var ax, bx, cx, ay, cy, x, y float64
	if dir == "ltr" {
		x, y = textTolerance, textTolerance
		ay, cy = prev.Top, cur.Top
		ax, bx, cx = prev.X0, prev.X1, cur.X0
	} else {
		x, y = textTolerance, textTolerance
		ay, cy = prev.X0, cur.X0
		ax, bx, cx = prev.Top, prev.Bottom, cur.Top
	}
	return cx < ax || cx > bx+x || math.Abs(cy-ay) > y
}

// isSpace is Python's str.isspace.
func isSpace(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsSpace(r) && !(r >= 0x1c && r <= 0x1f) {
			return false
		}
	}
	return true
}
