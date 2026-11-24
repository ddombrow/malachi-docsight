package layout

import "math"

// plane indexes items by position on a grid, to find those in an area
// quickly. It is pdfminer's Plane, including its iteration orders, which
// decide ties in the analysis.
type plane struct {
	bbox  Rect
	grid  map[[2]int][]Item
	seq   []Item // insertion order
	objs  map[Item]bool
	gsize float64
}

func newPlane(bbox Rect) *plane {
	return &plane{bbox: bbox, grid: map[[2]int][]Item{}, objs: map[Item]bool{}, gsize: 50}
}

// cells lists the grid cells an area covers, row by row.
func (p *plane) cells(r Rect) [][2]int {
	if r.X1 <= p.bbox.X0 || p.bbox.X1 <= r.X0 || r.Y1 <= p.bbox.Y0 || p.bbox.Y1 <= r.Y0 {
		return nil
	}
	x0, y0 := max(p.bbox.X0, r.X0), max(p.bbox.Y0, r.Y0)
	x1, y1 := min(p.bbox.X1, r.X1), min(p.bbox.Y1, r.Y1)
	// pdfminer's drange: range(int(v0) // d, int(v1 + d) // d)
	drange := func(v0, v1 float64) (int, int) {
		return floorDiv(int(math.Trunc(v0)), int(p.gsize)), floorDiv(int(math.Trunc(v1+p.gsize)), int(p.gsize))
	}
	gx0, gx1 := drange(x0, x1)
	gy0, gy1 := drange(y0, y1)
	if (gx1-gx0)*(gy1-gy0) > 1<<20 {
		return nil
	}
	var out [][2]int
	for gy := gy0; gy < gy1; gy++ {
		for gx := gx0; gx < gx1; gx++ {
			out = append(out, [2]int{gx, gy})
		}
	}
	return out
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && (a < 0) != (b < 0) {
		q--
	}
	return q
}

func (p *plane) add(it Item) {
	for _, k := range p.cells(it.Box()) {
		p.grid[k] = append(p.grid[k], it)
	}
	p.seq = append(p.seq, it)
	p.objs[it] = true
}

func (p *plane) remove(it Item) {
	for _, k := range p.cells(it.Box()) {
		list := p.grid[k]
		for i, o := range list {
			if o == it {
				p.grid[k] = append(list[:i:i], list[i+1:]...)
				break
			}
		}
	}
	delete(p.objs, it)
}

// all lists the items in the plane in insertion order.
func (p *plane) all() []Item {
	var out []Item
	for _, it := range p.seq {
		if p.objs[it] {
			out = append(out, it)
		}
	}
	return out
}

// anyOther reports whether an item other than a and b overlaps r. It
// stops at the first, and needs no deduplication, so it allocates nothing.
func (p *plane) anyOther(r Rect, a, b Item) bool {
	for _, k := range p.cells(r) {
		for _, o := range p.grid[k] {
			if o == a || o == b {
				continue
			}
			ob := o.Box()
			if ob.X1 <= r.X0 || r.X1 <= ob.X0 || ob.Y1 <= r.Y0 || r.Y1 <= ob.Y0 {
				continue
			}
			return true
		}
	}
	return false
}

// find lists the items overlapping r, in grid order.
func (p *plane) find(r Rect) []Item {
	var out []Item
	done := map[Item]bool{}
	for _, k := range p.cells(r) {
		for _, o := range p.grid[k] {
			if done[o] {
				continue
			}
			done[o] = true
			b := o.Box()
			if b.X1 <= r.X0 || r.X1 <= b.X0 || b.Y1 <= r.Y0 || r.Y1 <= b.Y0 {
				continue
			}
			out = append(out, o)
		}
	}
	return out
}
