package convert

import "encoding/binary"

// Word keeps the text of text boxes in a subdocument of its own, one story
// per box. A box belongs to a floating shape, anchored in the main text by
// a 0x08 character; PlcSpaMom gives each anchor's CP and shape id, and
// PlcftxbxTxt each story's range and the id of the shape holding it. A
// box in a group belongs to a child shape, while the anchor names the
// group: the drawing tree (DggInfo) maps one to the other.

const fibDggInfo = 50

// Office Art records in the drawing tree, beside those PowerPoint uses.
const (
	rtDgContainer   = 0xF002
	rtSpgrContainer = 0xF003
	rtFSP           = 0xF00A
)

type wordTextBoxes struct {
	stories []cpRange
	spids   []int         // the shape holding each story
	byCP    map[int][]int // an anchor's CP -> the stories its shape holds
	done    []bool
}

type cpRange struct{ lo, hi int }

// textBoxes reads the text box stories of the subdocument starting at base.
func (w *wordDoc) textBoxes(base int) *wordTextBoxes {
	tb := &wordTextBoxes{byCP: map[int][]int{}}
	fc, lcb := w.fibPart(fibPlcftxbxTxt)
	const ftxbxs = 22
	if lcb < 4+4+ftxbxs || fc < 0 || fc+lcb > len(w.table) || w.ccp[6] <= 0 {
		return tb
	}
	plc := w.table[fc : fc+lcb]
	n := (len(plc) - 4) / (4 + ftxbxs)
	end := base + w.ccp[6]
	cp := func(i int) int { return base + int(binary.LittleEndian.Uint32(plc[4*i:])) }
	for i := range n {
		lo, hi := cp(i), cp(i+1)
		if lo < base || hi > end || lo >= hi {
			continue
		}
		d := plc[4*(n+1)+ftxbxs*i:]
		if binary.LittleEndian.Uint16(d[8:]) != 0 { // fReusable: an unused slot
			continue
		}
		tb.spids = append(tb.spids, int(int32(binary.LittleEndian.Uint32(d[14:]))))
		tb.stories = append(tb.stories, cpRange{lo, hi})
	}
	tb.done = make([]bool, len(tb.stories))

	fc, lcb = w.fibPart(fibPlcSpaMom)
	const fspa = 26
	if lcb >= 4+4+fspa && fc >= 0 && fc+lcb <= len(w.table) {
		plc := w.table[fc : fc+lcb]
		m := (len(plc) - 4) / (4 + fspa)
		anchors := map[int]int{} // a top-level shape's id -> its anchor's CP
		for i := range m {
			spid := int(int32(binary.LittleEndian.Uint32(plc[4*(m+1)+fspa*i:])))
			anchors[spid] = int(binary.LittleEndian.Uint32(plc[4*i:]))
		}
		group := w.shapeGroups()
		for s := range tb.stories {
			spid := tb.spids[s]
			at, ok := anchors[spid]
			if !ok {
				at, ok = anchors[group[spid]]
			}
			if ok {
				tb.byCP[at] = append(tb.byCP[at], s)
			}
		}
	}
	return tb
}

// at renders the text boxes of the shape anchored at cp, each once.
func (tb *wordTextBoxes) at(cp int, render func(lo, hi int) []docxBlock) []docxBlock {
	var out []docxBlock
	for _, s := range tb.byCP[cp] {
		out = append(out, tb.story(s, render)...)
	}
	return out
}

// rest renders the text boxes not yet shown.
func (tb *wordTextBoxes) rest(render func(lo, hi int) []docxBlock) []docxBlock {
	var out []docxBlock
	for s := range tb.stories {
		out = append(out, tb.story(s, render)...)
	}
	return out
}

func (tb *wordTextBoxes) story(s int, render func(lo, hi int) []docxBlock) []docxBlock {
	if tb.done[s] {
		return nil
	}
	tb.done[s] = true
	r := tb.stories[s]
	return render(r.lo, r.hi)
}

// shapeGroups maps each shape inside a group in the main document's
// drawing to the id of its top-level group.
func (w *wordDoc) shapeGroups() map[int]int {
	out := map[int]int{}
	fc, lcb := w.fibPart(fibDggInfo)
	if lcb < 8 || fc < 0 || fc+lcb > len(w.table) {
		return out
	}
	b := w.table[fc : fc+lcb]
	dgg, ok := recordAt(b, 0)
	if !ok {
		return out
	}
	// The drawing group, then each drawing behind a byte saying whose:
	// 0 the main document, 1 the headers.
	for p := 8 + len(dgg.body); p+9 <= len(b); {
		label := b[p]
		dg, ok := recordAt(b, p+1)
		if !ok {
			break
		}
		p += 1 + 8 + len(dg.body)
		if label != 0 || dg.typ != rtDgContainer {
			continue
		}
		patriarch := dg.child(rtSpgrContainer)
		if patriarch == nil {
			continue
		}
		for _, top := range patriarch.children {
			if top.typ != rtSpgrContainer || len(top.children) == 0 {
				continue
			}
			id, ok := fspID(top.children[0])
			if !ok {
				continue
			}
			var walk func(r pptRecord)
			walk = func(r pptRecord) {
				if r.typ == rtSpContainer {
					if c, ok := fspID(r); ok {
						out[c] = id
					}
				}
				for _, c := range r.children {
					walk(c)
				}
			}
			walk(top)
		}
	}
	return out
}

// fspID is the id of the shape an SpContainer describes.
func fspID(sp pptRecord) (int, bool) {
	if f := sp.child(rtFSP); f != nil && len(f.body) >= 4 {
		return int(int32(binary.LittleEndian.Uint32(f.body))), true
	}
	return 0, false
}
