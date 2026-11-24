// Package extract runs a page's content streams and collects every
// character drawn, positioned and sized, as layout input. It is a port of
// pdfminer.six's page interpreter and text device (pdfinterp.py,
// pdfdevice.py, and the character half of converter.py).
package extract

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/ddombrow/malachi-docsight/pdf"
	"github.com/ddombrow/malachi-docsight/pdf/font"
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// matrix is a PDF transformation matrix [a b c d e f].
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

// mul returns m × n: m applied first, then n (pdfminer's mult_matrix(m, n)).
func (m matrix) mul(n matrix) matrix {
	return matrix{
		n[0]*m[0] + n[2]*m[1],
		n[1]*m[0] + n[3]*m[1],
		n[0]*m[2] + n[2]*m[3],
		n[1]*m[2] + n[3]*m[3],
		n[0]*m[4] + n[2]*m[5] + n[4],
		n[1]*m[4] + n[3]*m[5] + n[5],
	}
}

func (m matrix) translate(x, y float64) matrix {
	return matrix{m[0], m[1], m[2], m[3], x*m[0] + y*m[2] + m[4], x*m[1] + y*m[3] + m[5]}
}

func (m matrix) point(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

// rect transforms a rectangle and returns the box around the result.
func (m matrix) rect(r layout.Rect) layout.Rect {
	xs := [4]float64{}
	ys := [4]float64{}
	xs[0], ys[0] = m.point(r.X0, r.Y0)
	xs[1], ys[1] = m.point(r.X1, r.Y0)
	xs[2], ys[2] = m.point(r.X1, r.Y1)
	xs[3], ys[3] = m.point(r.X0, r.Y1)
	return layout.Rect{
		X0: min(xs[0], xs[1], xs[2], xs[3]), Y0: min(ys[0], ys[1], ys[2], ys[3]),
		X1: max(xs[0], xs[1], xs[2], xs[3]), Y1: max(ys[0], ys[1], ys[2], ys[3]),
	}
}

type textState struct {
	font      *font.Font
	size      float64
	charSpace float64
	wordSpace float64
	scaling   float64 // percent
	leading   float64 // stored negated, as pdfminer does
	rise      float64
	matrix    matrix
	line      [2]float64 // offset within the line, advanced by shown text
}

type state struct {
	ctm  matrix
	text textState
}

// Extractor reads pages of one document, sharing loaded fonts.
type Extractor struct {
	doc   *pdf.Document
	fonts map[pdf.Ref]*font.Font
	// MaxOps bounds the operators run per page, against content built to
	// never finish; zero means 10 million.
	MaxOps int
	// Paths records painted lines, rectangles and curves, which table
	// detection needs and text extraction does not.
	Paths bool
}

// New returns an extractor for doc.
func New(doc *pdf.Document) *Extractor {
	return &Extractor{doc: doc, fonts: map[pdf.Ref]*font.Font{}}
}

// Page runs a page's content and returns its characters, unanalyzed.
// Number is the 1-based page number, recorded on the result.
func (e *Extractor) Page(ctx context.Context, p *pdf.Page, number int) (*layout.Page, error) {
	mb := p.MediaBox
	x0, y0, x1, y1 := mb[0], mb[1], mb[2], mb[3]
	var ctm matrix
	switch p.Rotate {
	case 90:
		ctm = matrix{0, -1, 1, 0, -y0, x1}
	case 180:
		ctm = matrix{-1, 0, 0, -1, x1, y1}
	case 270:
		ctm = matrix{0, 1, -1, 0, y1, -x0}
	default:
		ctm = matrix{1, 0, 0, 1, -x0, -y0}
	}
	box := ctm.rect(layout.Rect{X0: x0, Y0: y0, X1: x1, Y1: y1})
	page := &layout.Page{Rect: layout.Rect{X1: math.Abs(box.X1 - box.X0), Y1: math.Abs(box.Y1 - box.Y0)}, Number: number}
	r := &run{e: e, ctx: ctx, out: &page.Items, limit: e.MaxOps}
	if r.limit == 0 {
		r.limit = 10_000_000
	}
	r.render(p.Resources, p.Document().ContentOf(p.Dict["Contents"]), ctm, map[*pdf.Stream]bool{})
	if r.err != nil {
		return page, r.err
	}
	return page, ctx.Err()
}

// run interprets one content stream (a page or a form) with its resources.
type run struct {
	e     *Extractor
	ctx   context.Context
	out   *[]layout.Item
	ops   int
	limit int
	err   error

	fonts   map[pdf.Name]*font.Font
	xobjs   pdf.Dict
	res     pdf.Dict
	ctm     matrix
	ts      textState
	gstack  []state
	args    []pdf.Object
	parents map[*pdf.Stream]bool // forms being run, to refuse cycles
	depth   int
	path    []pathSeg // the path being built, painted by S, f, B and kin
}

// pathSeg is a path construction operator and its operands, as pdfminer
// records them: m, l, c, v, y (with their coordinates) and h.
type pathSeg struct {
	op  byte
	pts []float64
}

func (r *run) render(res pdf.Dict, content []byte, ctm matrix, parents map[*pdf.Stream]bool) {
	doc := r.e.doc
	r.res = res
	r.fonts = map[pdf.Name]*font.Font{}
	for name, spec := range doc.Dict(res["Font"]) {
		r.fonts[name] = r.e.font(spec)
	}
	r.xobjs = doc.Dict(res["XObject"])
	r.ctm = ctm
	r.ts = textState{scaling: 100, matrix: identity}
	r.parents = parents
	pdf.Ops(content, func(op pdf.Op) bool {
		r.ops++
		if r.ops > r.limit {
			r.err = fmt.Errorf("pdf: page runs more than %d operators", r.limit)
			return false
		}
		if r.ops%4096 == 0 && r.ctx.Err() != nil {
			return false
		}
		r.args = append(r.args, op.Args...)
		r.exec(op)
		if len(r.args) > 1024 { // operands no operator took
			r.args = r.args[len(r.args)-64:]
		}
		return true
	})
}

// arity is how many operands each operator pdfminer implements takes.
// Operands are taken from the top of a stack that persists across
// operators, so junk left by one does not shift the next.
var arity = map[pdf.Keyword]int{
	"q": 0, "Q": 0, "cm": 6, "w": 1, "J": 1, "j": 1, "M": 1, "d": 2, "ri": 1, "i": 1, "gs": 1,
	"m": 2, "l": 2, "c": 6, "v": 4, "y": 4, "h": 0, "re": 4, "S": 0, "s": 0, "f": 0, "F": 0,
	"f*": 0, "B": 0, "B*": 0, "b": 0, "b*": 0, "n": 0, "W": 0, "W*": 0, "CS": 1, "cs": 1,
	"G": 1, "g": 1, "RG": 3, "rg": 3, "K": 4, "k": 4, "sh": 1, "BT": 0, "ET": 0, "BX": 0,
	"EX": 0, "MP": 1, "DP": 2, "BMC": 1, "BDC": 2, "EMC": 0, "Tc": 1, "Tw": 1, "Tz": 1,
	"TL": 1, "Tf": 2, "Tr": 1, "Ts": 1, "Td": 2, "TD": 2, "Tm": 6, "T*": 0, "TJ": 1, "Tj": 1,
	"'": 1, "\"": 3, "BI": 0, "Do": 1,
}

func (r *run) exec(op pdf.Op) {
	switch op.Name {
	case "SC", "sc", "SCN", "scn":
		// These take as many operands as the color space has components;
		// none affect text, so just consume them.
		r.args = r.args[:0]
		return
	}
	n, ok := arity[op.Name]
	if !ok {
		return // unknown operators leave their operands
	}
	if len(r.args) < n {
		r.args = r.args[:0]
		return
	}
	a := r.args[len(r.args)-n:]
	r.args = r.args[:len(r.args)-n]
	num := func(i int) (float64, bool) { return pdf.Num(a[i]) }
	nums := func() ([]float64, bool) {
		out := make([]float64, len(a))
		for i := range a {
			v, ok := num(i)
			if !ok {
				return nil, false
			}
			out[i] = v
		}
		return out, true
	}
	ts := &r.ts
	switch op.Name {
	case "q":
		if len(r.gstack) < 1024 {
			r.gstack = append(r.gstack, state{r.ctm, r.ts})
		}
	case "Q":
		if len(r.gstack) > 0 {
			s := r.gstack[len(r.gstack)-1]
			r.gstack = r.gstack[:len(r.gstack)-1]
			r.ctm, r.ts = s.ctm, s.text
		}
	case "cm":
		if v, ok := nums(); ok {
			r.ctm = matrix(v).mul(r.ctm)
		}
	case "BT":
		ts.matrix = identity
		ts.line = [2]float64{}
	case "Tc":
		if v, ok := num(0); ok {
			ts.charSpace = v
		}
	case "Tw":
		if v, ok := num(0); ok {
			ts.wordSpace = v
		}
	case "Tz":
		if v, ok := num(0); ok {
			ts.scaling = v
		}
	case "TL":
		if v, ok := num(0); ok {
			ts.leading = -v
		}
	case "Tf":
		name, _ := a[0].(pdf.Name)
		f, ok := r.fonts[name]
		if !ok {
			f = r.e.unknownFont()
		}
		ts.font = f
		if v, ok := num(1); ok {
			ts.size = v
		}
	case "Ts":
		if v, ok := num(0); ok {
			ts.rise = v
		}
	case "Td", "TD":
		tx, ok1 := num(0)
		ty, ok2 := num(1)
		if ok1 && ok2 {
			m := ts.matrix
			ts.matrix = matrix{m[0], m[1], m[2], m[3], tx*m[0] + ty*m[2] + m[4], tx*m[1] + ty*m[3] + m[5]}
		}
		if op.Name == "TD" && ok2 {
			ts.leading = ty
		}
		ts.line = [2]float64{}
	case "Tm":
		if v, ok := nums(); ok {
			ts.matrix = matrix(v)
			ts.line = [2]float64{}
		}
	case "T*":
		r.nextLine()
	case "TJ":
		if seq, ok := a[0].(pdf.Array); ok {
			r.show(seq)
		}
	case "Tj":
		r.show(pdf.Array{a[0]})
	case "'":
		r.nextLine()
		r.show(pdf.Array{a[0]})
	case "\"":
		if v, ok := num(0); ok {
			ts.wordSpace = v
		}
		if v, ok := num(1); ok {
			ts.charSpace = v
		}
		// The spec moves to the next line here; pdfminer does not. We
		// follow the spec (see pdf/README.md, deviations).
		r.nextLine()
		r.show(pdf.Array{a[2]})
	case "Do":
		name, _ := a[0].(pdf.Name)
		r.do(name)
	case "m", "l", "c", "v", "y":
		if v, ok := nums(); ok {
			r.path = append(r.path, pathSeg{op: op.Name[0], pts: v})
		}
	case "h":
		r.path = append(r.path, pathSeg{op: 'h'})
	case "re":
		if v, ok := nums(); ok {
			x, y, w, h := v[0], v[1], v[2], v[3]
			r.path = append(r.path, pathSeg{'m', []float64{x, y}}, pathSeg{'l', []float64{x + w, y}},
				pathSeg{'l', []float64{x + w, y + h}}, pathSeg{'l', []float64{x, y + h}}, pathSeg{op: 'h'})
		}
	case "S", "f", "F", "f*", "B", "B*":
		stroke := op.Name[0] == 'S' || op.Name[0] == 'B'
		fill := op.Name[0] != 'S'
		r.paint(stroke, fill)
	case "s", "b", "b*": // close, then paint
		r.path = append(r.path, pathSeg{op: 'h'})
		r.paint(true, op.Name[0] == 'b')
	case "n":
		r.path = nil
	}
}

// paint records the current path as lines, rectangles and curves, as
// pdfminer's paint_path does, and starts a new one.
func (r *run) paint(stroke, fill bool) {
	path := r.path
	r.path = nil
	if r.e.Paths {
		r.paintPath(path, stroke, fill)
	}
}

func (r *run) paintPath(path []pathSeg, stroke, fill bool) {
	if len(path) == 0 || path[0].op != 'm' {
		return // a path must begin with m (re is recorded as m l l l h)
	}
	shape := make([]byte, len(path))
	for i, s := range path {
		shape[i] = s.op
	}
	if n := strings.Count(string(shape), "m"); n > 1 {
		// Each subpath on its own: pdfminer's re.finditer("m[^m]+").
		for i := 0; i < len(path); {
			j := i + 1
			for j < len(path) && path[j].op != 'm' {
				j++
			}
			if j-i > 1 {
				r.paintPath(path[i:j], stroke, fill)
			}
			i = j
		}
		return
	}
	// Each segment's end point; h ends where the subpath began.
	pts := make([]layout.Point, len(path))
	for i, s := range path {
		var x, y float64
		if s.op == 'h' {
			x, y = path[0].pts[len(path[0].pts)-2], path[0].pts[len(path[0].pts)-1]
		} else if len(s.pts) >= 2 {
			x, y = s.pts[len(s.pts)-2], s.pts[len(s.pts)-1]
		}
		x, y = r.ctm.point(x, y)
		pts[i] = layout.Point{X: x, Y: y}
	}
	sh := string(shape)
	// A closed path's last l back to its start is redundant.
	if len(sh) > 3 && strings.HasSuffix(sh, "lh") && pts[len(pts)-2] == pts[0] {
		sh = sh[:len(sh)-2] + "h"
		pts = pts[:len(pts)-1]
	}
	var item *layout.Path
	switch sh {
	case "mlh", "ml":
		item = layout.NewPath(layout.PathLine, pts[:2], stroke, fill)
	case "mlllh", "mllll":
		p := pts
		closed := p[0] == p[4]
		square := p[0].X == p[1].X && p[1].Y == p[2].Y && p[2].X == p[3].X && p[3].Y == p[0].Y ||
			p[0].Y == p[1].Y && p[1].X == p[2].X && p[2].Y == p[3].Y && p[3].X == p[0].X
		if closed && square {
			x0, y0, x1, y1 := p[0].X, p[0].Y, p[2].X, p[2].Y
			corners := []layout.Point{{X: x0, Y: y0}, {X: x1, Y: y0}, {X: x1, Y: y1}, {X: x0, Y: y1}}
			item = layout.NewPath(layout.PathRect, corners, stroke, fill)
		} else {
			item = layout.NewPath(layout.PathCurve, pts, stroke, fill)
		}
	default:
		item = layout.NewPath(layout.PathCurve, pts, stroke, fill)
	}
	*r.out = append(*r.out, item)
}

func (r *run) nextLine() {
	m := r.ts.matrix
	r.ts.matrix = matrix{m[0], m[1], m[2], m[3], r.ts.leading*m[2] + m[4], r.ts.leading*m[3] + m[5]}
	r.ts.line = [2]float64{}
}

// show draws a TJ sequence: strings, and numbers that move the next glyph
// back by thousandths of the font size.
func (r *run) show(seq pdf.Array) {
	ts := &r.ts
	f := ts.font
	if f == nil {
		return
	}
	m := ts.matrix.mul(r.ctm)
	scaling := ts.scaling * 0.01
	charSpace := ts.charSpace * scaling
	wordSpace := ts.wordSpace * scaling
	if f.Multibyte() {
		wordSpace = 0
	}
	dxscale := 0.001 * ts.size * scaling
	x, y := ts.line[0], ts.line[1]
	needCharSpace := false
	for _, o := range seq {
		switch v := o.(type) {
		case int, float64:
			n, _ := pdf.Num(v)
			if f.Vertical() {
				y -= n * dxscale
			} else {
				x -= n * dxscale
			}
			needCharSpace = true
		case pdf.String:
			for _, cid := range f.Decode([]byte(v)) {
				if needCharSpace {
					if f.Vertical() {
						y += charSpace
					} else {
						x += charSpace
					}
				}
				adv := r.char(m.translate(x, y), f, cid, scaling)
				if f.Vertical() {
					y += adv
				} else {
					x += adv
				}
				if cid == 32 && wordSpace != 0 {
					if f.Vertical() {
						y += wordSpace
					} else {
						x += wordSpace
					}
				}
				needCharSpace = true
			}
		}
	}
	ts.line = [2]float64{x, y}
}

// char records one glyph and returns its advance (pdfminer's LTChar).
func (r *run) char(m matrix, f *font.Font, cid int, scaling float64) float64 {
	ts := &r.ts
	text, ok := f.Unicode(cid)
	if !ok {
		text = fmt.Sprintf("(cid:%d)", cid)
	}
	size := ts.size
	adv := f.Width(cid) * size * scaling
	var box layout.Rect
	if f.Vertical() {
		vx, vxOK, vy := f.Disp(cid)
		if vxOK {
			vx = vx * size * 0.001
		} else {
			vx = size * 0.5
		}
		vy = (1000 - vy) * size * 0.001
		box = layout.Rect{X0: -vx, Y0: vy + ts.rise + adv, X1: -vx + size, Y1: vy + ts.rise}
	} else {
		descent := f.Descent() * size
		box = layout.Rect{X0: 0, Y0: descent + ts.rise, X1: adv, Y1: descent + ts.rise + size}
	}
	bb := m.rect(box)
	c := &layout.Char{
		Rect:     bb,
		Text:     text,
		Font:     f.Name,
		Adv:      adv,
		Upright:  m[0]*m[3]*scaling > 0 && m[1]*m[2] <= 0,
		Vertical: f.Vertical(),
	}
	if f.Vertical() {
		c.Size = bb.Width()
	} else {
		c.Size = bb.Height()
	}
	*r.out = append(*r.out, c)
	return adv
}

// do runs a form XObject as a figure. Images draw no text.
func (r *run) do(name pdf.Name) {
	doc := r.e.doc
	s := doc.Stream(r.xobjs[name])
	if s == nil || doc.Name(s.Dict["Subtype"]) != "Form" || s.Dict["BBox"] == nil {
		return
	}
	if r.parents[s] || r.depth >= 32 {
		return // a form that draws itself
	}
	fm := identity
	if a := doc.Array(s.Dict["Matrix"]); len(a) == 6 {
		for i, v := range a {
			fm[i], _ = doc.Num(v)
		}
	}
	res := doc.Dict(s.Dict["Resources"])
	if res == nil {
		res = r.res // forms before PDF 1.2 use the page's resources
	}
	content, _ := s.Decode()
	fig := &layout.Figure{Name: string(name)}
	sub := &run{e: r.e, ctx: r.ctx, out: &fig.Items, limit: r.limit, ops: r.ops, depth: r.depth + 1}
	parents := map[*pdf.Stream]bool{s: true}
	for p := range r.parents {
		parents[p] = true
	}
	sub.render(res, content, fm.mul(r.ctm), parents)
	r.ops = sub.ops
	if sub.err != nil {
		r.err = sub.err
	}
	*r.out = append(*r.out, fig)
}

func (e *Extractor) font(spec pdf.Object) *font.Font {
	ref, isRef := spec.(pdf.Ref)
	if isRef {
		if f, ok := e.fonts[ref]; ok {
			return f
		}
	}
	f := font.Load(e.doc, e.doc.Dict(spec))
	if isRef {
		e.fonts[ref] = f
	}
	return f
}

// unknownFont stands in for a font the resources do not define.
func (e *Extractor) unknownFont() *font.Font {
	return font.Load(e.doc, pdf.Dict{})
}
