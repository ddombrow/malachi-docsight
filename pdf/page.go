package pdf

import (
	"bytes"
)

// Page is one page of a document, with its inherited attributes resolved.
type Page struct {
	Dict      Dict
	Resources Dict
	MediaBox  [4]float64
	CropBox   [4]float64
	Rotate    int // 0, 90, 180 or 270
	doc       *Document
}

// inheritable attributes pass from page tree nodes to the pages below.
var inheritable = []Name{"Resources", "MediaBox", "CropBox", "Rotate"}

// Pages returns the document's pages in order. A page tree too damaged to
// walk falls back to every page object in the file, as pdfminer does.
func (d *Document) Pages() []*Page {
	var pages []*Page
	seen := map[Ref]bool{}
	var walk func(o Object, inherited Dict, depth int)
	walk = func(o Object, inherited Dict, depth int) {
		if r, ok := o.(Ref); ok {
			if seen[r] {
				return
			}
			seen[r] = true
		}
		node := d.Dict(o)
		if node == nil || depth > 64 {
			return
		}
		attrs := Dict{}
		for k, v := range inherited {
			attrs[k] = v
		}
		for _, k := range inheritable {
			if v, ok := node[k]; ok {
				attrs[k] = v
			}
		}
		if kids, ok := d.Resolve(node["Kids"]).(Array); ok && node["Type"] != Name("Page") {
			for _, k := range kids {
				walk(k, attrs, depth+1)
			}
			return
		}
		pages = append(pages, d.newPage(node, attrs))
	}
	if cat := d.catalog(); cat != nil {
		walk(cat["Pages"], nil, 0)
	}
	if len(pages) == 0 {
		for _, e := range d.sortedEntries() {
			if dict := d.Dict(Ref{e.num, e.gen}); dict != nil && dict["Type"] == Name("Page") {
				pages = append(pages, d.newPage(dict, dict))
			}
		}
	}
	return pages
}

type numbered struct{ num, gen int }

// sortedEntries lists the objects stored directly in the file in file order.
func (d *Document) sortedEntries() []numbered {
	type off struct {
		numbered
		offset int
	}
	var all []off
	for num, e := range d.xref {
		if !e.inStm {
			all = append(all, off{numbered{num, e.gen}, e.offset})
		}
	}
	for i := 1; i < len(all); i++ { // insertion sort is fine: rarely used
		for j := i; j > 0 && all[j].offset < all[j-1].offset; j-- {
			all[j], all[j-1] = all[j-1], all[j]
		}
	}
	out := make([]numbered, len(all))
	for i, a := range all {
		out[i] = a.numbered
	}
	return out
}

func (d *Document) newPage(node, attrs Dict) *Page {
	p := &Page{Dict: node, Resources: d.Dict(attrs["Resources"]), doc: d}
	p.MediaBox = d.rect(attrs["MediaBox"], [4]float64{0, 0, 612, 792})
	p.CropBox = d.rect(attrs["CropBox"], p.MediaBox)
	r, _ := d.Int(attrs["Rotate"])
	p.Rotate = ((r % 360) + 360) % 360 / 90 * 90
	return p
}

func (d *Document) rect(o Object, def [4]float64) [4]float64 {
	a := d.Array(o)
	if len(a) != 4 {
		return def
	}
	var r [4]float64
	for i, e := range a {
		v, ok := d.Num(e)
		if !ok {
			return def
		}
		r[i] = v
	}
	return r
}

// Document returns the document the page belongs to.
func (p *Page) Document() *Document { return p.doc }

// Content returns the page's content streams, decoded and joined.
func (p *Page) Content() []byte {
	return p.doc.ContentOf(p.Dict["Contents"])
}

// ContentOf decodes and joins a Contents value: one stream or an array of
// them. Streams that fail to decode contribute what decoded.
func (d *Document) ContentOf(o Object) []byte {
	var parts [][]byte
	add := func(s *Stream) {
		if s == nil {
			return
		}
		data, _ := s.Decode()
		parts = append(parts, data)
	}
	switch v := d.Resolve(o).(type) {
	case *Stream:
		add(v)
	case Array:
		for _, e := range v {
			add(d.Stream(e))
		}
	}
	return bytes.Join(parts, []byte("\n"))
}

// Op is one operator in a content stream, with its operands.
type Op struct {
	Name Keyword
	Args []Object
	// Inline is the dictionary of an inline image (operator "BI"), whose
	// data has been skipped.
	Inline Dict
}

// Ops reads the operators in a content stream. Malformed content ends the
// sequence at the damage rather than failing.
func Ops(content []byte, yield func(Op) bool) {
	p := &parser{b: content, content: true}
	var args []Object
	for {
		o, err := p.object(0)
		if err != nil {
			return
		}
		k, ok := o.(Keyword)
		if !ok {
			// Operators take few operands, but CMap blocks such as
			// beginbfchar/endbfchar hold hundreds; bound junk beyond that.
			if len(args) < 1<<16 {
				args = append(args, o)
			}
			continue
		}
		switch k {
		case "BI":
			if !yield(Op{Name: "BI", Inline: inlineImage(p)}) {
				return
			}
			args = args[:0]
			continue
		case "]", ">>", ">", ")", "{", "}":
			continue // stray delimiters
		}
		if !yield(Op{Name: k, Args: args}) {
			return
		}
		args = nil
	}
}

// inlineImage reads an inline image's dictionary and skips its data, up to
// and including EI.
func inlineImage(p *parser) Dict {
	d := Dict{}
	for {
		k, err := p.object(0)
		if err != nil {
			return d
		}
		if k == Keyword("ID") {
			break
		}
		name, ok := k.(Name)
		if !ok {
			continue
		}
		v, err := p.object(0)
		if err != nil {
			return d
		}
		d[name] = v
	}
	if p.pos < len(p.b) && isSpace(p.b[p.pos]) {
		p.pos++
	}
	// The data ends at "EI" standing alone: after whitespace and before
	// whitespace or the end. Data can contain "EI" by chance; requiring the
	// whitespace around it, as pdfminer does, avoids most false ends.
	for i := p.pos; i+1 < len(p.b); i++ {
		if p.b[i] == 'E' && p.b[i+1] == 'I' && (i == p.pos || isSpace(p.b[i-1])) &&
			(i+2 == len(p.b) || isSpace(p.b[i+2]) || isDelim(p.b[i+2])) {
			p.pos = i + 2
			return d
		}
	}
	p.pos = len(p.b)
	return d
}
