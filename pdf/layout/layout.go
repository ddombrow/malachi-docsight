// Package layout groups positioned characters into words, lines and text
// boxes, and orders the boxes for reading. It is a port of pdfminer.six's
// layout analysis (layout.py), so text comes out in the order and with the
// spacing pdfminer (and so markitdown) gives.
package layout

import (
	"container/heap"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Params tunes the analysis; DefaultParams are pdfminer's LAParams.
type Params struct {
	LineOverlap    float64
	CharMargin     float64
	LineMargin     float64
	WordMargin     float64
	BoxesFlow      float64
	NoBoxesFlow    bool // order boxes by position alone (boxes_flow=None)
	DetectVertical bool
}

// DefaultParams are pdfminer.six's defaults.
var DefaultParams = Params{LineOverlap: 0.5, CharMargin: 2.0, LineMargin: 0.5, WordMargin: 0.1, BoxesFlow: 0.5}

// Rect is a bounding box in PDF user space: x grows right, y grows up.
type Rect struct{ X0, Y0, X1, Y1 float64 }

func (r Rect) Width() float64  { return r.X1 - r.X0 }
func (r Rect) Height() float64 { return r.Y1 - r.Y0 }

func (r Rect) hoverlaps(o Rect) bool { return o.X0 <= r.X1 && r.X0 <= o.X1 }
func (r Rect) voverlaps(o Rect) bool { return o.Y0 <= r.Y1 && r.Y0 <= o.Y1 }

func (r Rect) hdistance(o Rect) float64 {
	if r.hoverlaps(o) {
		return 0
	}
	return min(math.Abs(r.X0-o.X1), math.Abs(r.X1-o.X0))
}

func (r Rect) vdistance(o Rect) float64 {
	if r.voverlaps(o) {
		return 0
	}
	return min(math.Abs(r.Y0-o.Y1), math.Abs(r.Y1-o.Y0))
}

func (r Rect) hoverlap(o Rect) float64 {
	if r.hoverlaps(o) {
		return min(math.Abs(r.X0-o.X1), math.Abs(r.X1-o.X0))
	}
	return 0
}

func (r Rect) voverlap(o Rect) float64 {
	if r.voverlaps(o) {
		return min(math.Abs(r.Y0-o.Y1), math.Abs(r.Y1-o.Y0))
	}
	return 0
}

// empty is an inverted box that any added box replaces.
var empty = Rect{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}

func (r *Rect) extend(o Rect) {
	r.X0, r.Y0 = min(r.X0, o.X0), min(r.Y0, o.Y0)
	r.X1, r.Y1 = max(r.X1, o.X1), max(r.Y1, o.Y1)
}

// Item is something on a page: a *Char or a *Figure before analysis; after
// it, also *TextBox and *TextLine.
type Item interface{ Box() Rect }

// Char is one drawn character.
type Char struct {
	Rect
	Text     string
	Font     string
	Size     float64 // height for horizontal text, width for vertical
	Adv      float64
	Upright  bool
	Vertical bool
}

func (c *Char) Box() Rect { return c.Rect }

// Figure is the content of a form XObject. Like pdfminer, the analysis
// leaves its characters as drawn.
type Figure struct {
	Rect
	Name  string
	Items []Item
}

func (f *Figure) Box() Rect { return f.Rect }

// Page is one page's content.
type Page struct {
	Rect
	Number int
	Items  []Item // as drawn; after Analyze, boxes then other items
}

func (p *Page) Box() Rect { return p.Rect }

// TextLine is a line of characters, with spaces and a final newline added
// by the analysis.
type TextLine struct {
	Rect
	Vertical bool
	Chars    []*Char
	text     []string // each char's text, and the added spaces and newline
	wordMarg float64
	edge     float64 // x1 (horizontal) or y0 (vertical) of the last char
}

func (l *TextLine) Box() Rect { return l.Rect }

func newLine(vertical bool, wordMargin float64) *TextLine {
	l := &TextLine{Rect: empty, Vertical: vertical, wordMarg: wordMargin}
	if vertical {
		l.edge = math.Inf(-1)
	} else {
		l.edge = math.Inf(1)
	}
	return l
}

func (l *TextLine) add(c *Char) {
	if l.wordMarg != 0 {
		margin := l.wordMarg * max(c.Width(), c.Height())
		if !l.Vertical && l.edge < c.X0-margin || l.Vertical && c.Y1+margin < l.edge {
			l.text = append(l.text, " ")
		}
	}
	if l.Vertical {
		l.edge = c.Y0
	} else {
		l.edge = c.X1
	}
	l.text = append(l.text, c.Text)
	l.Chars = append(l.Chars, c)
	l.extend(c.Rect)
}

// Text is the line's text, ending in a newline once analyzed.
func (l *TextLine) Text() string { return strings.Join(l.text, "") }

func (l *TextLine) analyze() { l.text = append(l.text, "\n") }

// isEmpty is pdfminer's LTTextLine.is_empty.
func (l *TextLine) isEmpty() bool {
	return l.Width() <= 0 || l.Height() <= 0 || isPySpace(l.Text())
}

// isPySpace is Python's str.isspace: true for a non-empty string of
// whitespace, which in Python includes the separators U+001C to U+001F.
func isPySpace(s string) bool {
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

// TextBox is a block of lines, such as a paragraph.
type TextBox struct {
	Rect
	Vertical bool
	Lines    []*TextLine
	index    int
}

func (b *TextBox) Box() Rect { return b.Rect }

// Text is the box's lines' text.
func (b *TextBox) Text() string {
	var s strings.Builder
	for _, l := range b.Lines {
		s.WriteString(l.Text())
	}
	return s.String()
}

func (b *TextBox) analyze() {
	for _, l := range b.Lines {
		l.analyze()
	}
	if b.Vertical {
		slices.SortStableFunc(b.Lines, func(x, y *TextLine) int { return cmpF(-x.X1, -y.X1) })
	} else {
		slices.SortStableFunc(b.Lines, func(x, y *TextLine) int { return cmpF(-x.Y1, -y.Y1) })
	}
}

func cmpF(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// group is a node of the hierarchy of boxes that orders them.
type group struct {
	Rect
	tbrl  bool
	elems []Item // *TextBox or *group
}

func (g *group) Box() Rect { return g.Rect }

func (g *group) analyze(p Params) {
	for _, e := range g.elems {
		analyzeElem(e, p)
	}
	bf := p.BoxesFlow
	key := func(it Item) float64 {
		r := it.Box()
		if g.tbrl {
			return -(1+bf)*(r.X0+r.X1) - (1-bf)*r.Y1
		}
		return (1-bf)*r.X0 - (1+bf)*(r.Y0+r.Y1)
	}
	slices.SortStableFunc(g.elems, func(a, b Item) int { return cmpF(key(a), key(b)) })
}

func analyzeElem(e Item, p Params) {
	switch v := e.(type) {
	case *TextBox:
		v.analyze()
	case *group:
		v.analyze(p)
	}
}

func assignIndex(e Item, next *int) {
	switch v := e.(type) {
	case *TextBox:
		v.index = *next
		*next++
	case *group:
		for _, c := range v.elems {
			assignIndex(c, next)
		}
	}
}

// Analyze lays out a page: its characters become text boxes in reading
// order, followed by its figures (as drawn) and whitespace-only lines.
func Analyze(page *Page, p Params) {
	var chars []*Char
	var others []Item
	for _, it := range page.Items {
		if c, ok := it.(*Char); ok {
			chars = append(chars, c)
		} else {
			others = append(others, it)
		}
	}
	if len(chars) == 0 {
		return
	}
	lines := groupChars(p, chars)
	var kept, empties []*TextLine
	for _, l := range lines {
		if l.isEmpty() {
			empties = append(empties, l)
		} else {
			kept = append(kept, l)
		}
	}
	for _, l := range empties {
		l.analyze()
	}
	boxes := groupLines(page.Rect, p, kept)
	if p.NoBoxesFlow {
		for _, b := range boxes {
			b.analyze()
		}
		key := func(b *TextBox) [3]float64 {
			if b.Vertical {
				return [3]float64{0, -b.X1, -b.Y0}
			}
			return [3]float64{1, -b.Y0, b.X0}
		}
		slices.SortStableFunc(boxes, func(a, b *TextBox) int {
			ka, kb := key(a), key(b)
			for i := range 3 {
				if c := cmpF(ka[i], kb[i]); c != 0 {
					return c
				}
			}
			return 0
		})
	} else {
		groups := groupBoxes(page.Rect, boxes)
		next := 0
		for _, g := range groups {
			analyzeElem(g, p)
			assignIndex(g, &next)
		}
		slices.SortStableFunc(boxes, func(a, b *TextBox) int { return a.index - b.index })
	}
	items := make([]Item, 0, len(boxes)+len(others)+len(empties))
	for _, b := range boxes {
		items = append(items, b)
	}
	items = append(items, others...)
	for _, l := range empties {
		items = append(items, l)
	}
	page.Items = items
}

// groupChars joins characters, in drawing order, into lines.
func groupChars(p Params, chars []*Char) []*TextLine {
	var out []*TextLine
	var line *TextLine
	var obj0 *Char
	for _, obj1 := range chars {
		if obj0 != nil {
			a, b := obj0.Rect, obj1.Rect
			halign := a.voverlaps(b) &&
				min(a.Height(), b.Height())*p.LineOverlap < a.voverlap(b) &&
				a.hdistance(b) < max(a.Width(), b.Width())*p.CharMargin
			valign := p.DetectVertical && a.hoverlaps(b) &&
				min(a.Width(), b.Width())*p.LineOverlap < a.hoverlap(b) &&
				a.vdistance(b) < max(a.Height(), b.Height())*p.CharMargin
			switch {
			case line != nil && (halign && !line.Vertical || valign && line.Vertical):
				line.add(obj1)
			case line != nil:
				out = append(out, line)
				line = nil
			case valign && !halign:
				line = newLine(true, p.WordMargin)
				line.add(obj0)
				line.add(obj1)
			case halign && !valign:
				line = newLine(false, p.WordMargin)
				line.add(obj0)
				line.add(obj1)
			default:
				line = newLine(false, p.WordMargin)
				line.add(obj0)
				out = append(out, line)
				line = nil
			}
		}
		obj0 = obj1
	}
	if line == nil {
		line = newLine(false, p.WordMargin)
		line.add(obj0)
	}
	return append(out, line)
}

// neighbors finds lines near l that are the same height (width) and
// aligned on the left, right or center (top, bottom or center).
func (l *TextLine) neighbors(plane *plane, ratio float64) []*TextLine {
	var out []*TextLine
	if l.Vertical {
		d := ratio * l.Width()
		for _, it := range plane.find(Rect{l.X0 - d, l.Y0, l.X1 + d, l.Y1}) {
			o, ok := it.(*TextLine)
			if !ok || !o.Vertical || math.Abs(o.Width()-l.Width()) > d {
				continue
			}
			if math.Abs(o.Y0-l.Y0) <= d || math.Abs(o.Y1-l.Y1) <= d ||
				math.Abs((o.Y0+o.Y1)/2-(l.Y0+l.Y1)/2) <= d {
				out = append(out, o)
			}
		}
		return out
	}
	d := ratio * l.Height()
	for _, it := range plane.find(Rect{l.X0, l.Y0 - d, l.X1, l.Y1 + d}) {
		o, ok := it.(*TextLine)
		if !ok || o.Vertical || math.Abs(o.Height()-l.Height()) > d {
			continue
		}
		if math.Abs(o.X0-l.X0) <= d || math.Abs(o.X1-l.X1) <= d ||
			math.Abs((o.X0+o.X1)/2-(l.X0+l.X1)/2) <= d {
			out = append(out, o)
		}
	}
	return out
}

// groupLines joins neighboring lines into boxes.
func groupLines(bbox Rect, p Params, lines []*TextLine) []*TextBox {
	pl := newPlane(bbox)
	for _, l := range lines {
		pl.add(l)
	}
	boxes := map[*TextLine]*TextBox{}
	for _, line := range lines {
		members := []*TextLine{line}
		for _, o := range line.neighbors(pl, p.LineMargin) {
			members = append(members, o)
			if b, ok := boxes[o]; ok {
				delete(boxes, o)
				members = append(members, b.Lines...)
			}
		}
		box := &TextBox{Rect: empty, Vertical: line.Vertical}
		seen := map[*TextLine]bool{}
		for _, m := range members {
			if seen[m] {
				continue
			}
			seen[m] = true
			box.Lines = append(box.Lines, m)
			box.extend(m.Rect)
			boxes[m] = box
		}
	}
	var out []*TextBox
	done := map[*TextBox]bool{}
	for _, l := range lines {
		b, ok := boxes[l]
		if !ok || done[b] {
			continue
		}
		done[b] = true
		if b.Width() > 0 && b.Height() > 0 {
			out = append(out, b)
		}
	}
	return out
}

// pair is a candidate merge of two elements, ordered as pdfminer's heap
// tuples: (skipIsany, distance, id1, id2).
type pair struct {
	skip     bool
	dist     float64
	id1, id2 int
	a, b     Item
}

type pairHeap []pair

func (h pairHeap) Len() int { return len(h) }
func (h pairHeap) Less(i, j int) bool {
	x, y := h[i], h[j]
	if x.skip != y.skip {
		return !x.skip
	}
	if x.dist != y.dist {
		return x.dist < y.dist
	}
	if x.id1 != y.id1 {
		return x.id1 < y.id1
	}
	return x.id2 < y.id2
}
func (h pairHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *pairHeap) Push(x any)   { *h = append(*h, x.(pair)) }
func (h *pairHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// groupBoxes merges boxes bottom-up, closest pair first, into the
// hierarchy whose order is the reading order.
func groupBoxes(bbox Rect, boxes []*TextBox) []Item {
	dist := func(a, b Item) float64 {
		r, s := a.Box(), b.Box()
		x0, y0 := min(r.X0, s.X0), min(r.Y0, s.Y0)
		x1, y1 := max(r.X1, s.X1), max(r.Y1, s.Y1)
		return (x1-x0)*(y1-y0) - r.Width()*r.Height() - s.Width()*s.Height()
	}
	ids := map[Item]int{}
	nextID := 0
	id := func(it Item) int {
		if v, ok := ids[it]; ok {
			return v
		}
		ids[it] = nextID
		nextID++
		return ids[it]
	}
	pl := newPlane(bbox)
	h := &pairHeap{}
	for i := range boxes {
		id(boxes[i])
	}
	for i := range boxes {
		for j := i + 1; j < len(boxes); j++ {
			*h = append(*h, pair{false, dist(boxes[i], boxes[j]), id(boxes[i]), id(boxes[j]), boxes[i], boxes[j]})
		}
	}
	heap.Init(h)
	for _, b := range boxes {
		pl.add(b)
	}
	done := map[int]bool{}
	isany := func(a, b Item) bool {
		r, s := a.Box(), b.Box()
		area := Rect{min(r.X0, s.X0), min(r.Y0, s.Y0), max(r.X1, s.X1), max(r.Y1, s.Y1)}
		return pl.anyOther(area, a, b)
	}
	for h.Len() > 0 {
		pr := heap.Pop(h).(pair)
		if done[pr.id1] || done[pr.id2] {
			continue
		}
		if !pr.skip && isany(pr.a, pr.b) {
			pr.skip = true
			heap.Push(h, pr)
			continue
		}
		g := &group{Rect: empty, elems: []Item{pr.a, pr.b}}
		for _, e := range g.elems {
			g.extend(e.Box())
			switch v := e.(type) {
			case *TextBox:
				g.tbrl = g.tbrl || v.Vertical
			case *group:
				g.tbrl = g.tbrl || v.tbrl
			}
		}
		pl.remove(pr.a)
		pl.remove(pr.b)
		done[pr.id1], done[pr.id2] = true, true
		gid := id(g)
		for _, other := range pl.all() {
			heap.Push(h, pair{false, dist(g, other), gid, id(other), g, other})
		}
		pl.add(g)
	}
	return pl.all()
}

// Text renders a page as pdfminer's TextConverter does: each box's lines,
// a newline after each box, figures' characters as drawn, and a form feed
// at the end.
func Text(page *Page) string {
	var b strings.Builder
	var render func(it Item)
	render = func(it Item) {
		switch v := it.(type) {
		case *TextBox:
			b.WriteString(v.Text())
			b.WriteString("\n")
		case *TextLine:
			b.WriteString(v.Text())
		case *Figure:
			for _, c := range v.Items {
				render(c)
			}
		case *Char:
			b.WriteString(v.Text)
		}
	}
	for _, it := range page.Items {
		render(it)
	}
	b.WriteString("\f")
	return b.String()
}

// Point is a position in user space.
type Point struct{ X, Y float64 }

// PathKind classifies a painted path as pdfminer does.
type PathKind int

const (
	PathCurve PathKind = iota // any other shape, as a polyline of its points
	PathLine                  // one straight segment
	PathRect                  // an axis-aligned rectangle
)

// Path is a painted path: a line, rectangle or curve, with the points
// pdfminer keeps for it (each segment's end point). Layout analysis leaves
// paths alone; table detection reads their edges.
type Path struct {
	Rect
	Kind         PathKind
	Pts          []Point
	Stroke, Fill bool
}

func (p *Path) Box() Rect { return p.Rect }

// boundPts is the box around points.
func boundPts(pts []Point) Rect {
	r := empty
	for _, p := range pts {
		r.extend(Rect{p.X, p.Y, p.X, p.Y})
	}
	return r
}

// NewPath builds a path item from its points.
func NewPath(kind PathKind, pts []Point, stroke, fill bool) *Path {
	return &Path{Rect: boundPts(pts), Kind: kind, Pts: pts, Stroke: stroke, Fill: fill}
}
