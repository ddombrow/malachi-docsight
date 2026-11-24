// Package font maps the bytes a PDF shows to text and glyph geometry: it
// decodes character codes, maps them to Unicode (ToUnicode CMaps, simple
// encodings with Differences, embedded font tables), and supplies widths,
// descent and vertical displacement. It follows pdfminer.six's pdffont, so
// characters come out as pdfminer reports them.
package font

import (
	"strings"

	"github.com/ddombrow/malachi-docsight/pdf"
)

// Font is a loaded font.
type Font struct {
	// Name is the font's PostScript name from its descriptor, such as
	// "ABCDEF+Times-Roman", or "unknown".
	Name string

	multibyte bool
	cm        cmap // CID fonts

	// Unicode mapping: the ToUnicode map first, then the encoding.
	unicode    toUnicode
	identityU  bool           // CID is the code point
	encodingU  map[int]string // simple fonts
	hasUnicode bool           // CID fonts: some mapping was found

	widths       map[int]float64
	charWidths   map[string]float64 // standard 14 metrics, by character
	defaultWidth float64
	descent      float64
	hscale       float64
	vscale       float64

	vertical    bool
	disps       map[int][2]float64
	defaultDisp [2]float64 // vx (NaN when unset), vy
	dispVxSet   map[int]bool
}

type metrics struct {
	name            string // the font the metrics are for: "Arial" uses Helvetica's
	ascent, descent float64
	bbox            [4]float64
	widths          map[string]float64
}

// Load reads a font dictionary. It never fails: a font it cannot make sense
// of loads with what it has, as pdfminer's does, so its text still comes
// out, perhaps as "(cid:N)".
func Load(doc *pdf.Document, spec pdf.Dict) *Font {
	subtype := string(doc.Name(spec["Subtype"]))
	if subtype == "" {
		subtype = "Type1"
	}
	switch subtype {
	case "Type0":
		descendants := doc.Array(spec["DescendantFonts"])
		var sub pdf.Dict
		if len(descendants) > 0 {
			sub = doc.Dict(descendants[0])
		}
		merged := pdf.Dict{}
		for k, v := range sub {
			merged[k] = v
		}
		for _, k := range []pdf.Name{"Encoding", "ToUnicode"} {
			if v, ok := spec[k]; ok {
				merged[k] = doc.Resolve(v)
			}
		}
		return loadCID(doc, merged)
	case "CIDFontType0", "CIDFontType2":
		return loadCID(doc, spec)
	case "Type3":
		return loadType3(doc, spec)
	}
	return loadType1(doc, spec)
}

// Unicode returns the text for a CID, if the font maps it.
func (f *Font) Unicode(cid int) (string, bool) {
	if f.unicode != nil {
		if s, ok := f.unicode[cid]; ok {
			return s, true
		}
	}
	if f.identityU {
		if cid < 0 || cid > 0x10FFFF || (cid >= 0xD800 && cid < 0xE000) {
			return "", false
		}
		return string(rune(cid)), true
	}
	if f.encodingU != nil {
		s, ok := f.encodingU[cid]
		return s, ok
	}
	return "", false
}

// Decode splits shown bytes into CIDs.
func (f *Font) Decode(b []byte) []int {
	if f.cm != nil {
		return f.cm.decode(b)
	}
	out := make([]int, len(b))
	for i, c := range b {
		out[i] = int(c)
	}
	return out
}

// Multibyte says whether codes may be more than one byte, in which case
// word spacing does not apply.
func (f *Font) Multibyte() bool { return f.multibyte }

// Vertical says whether the font writes top to bottom.
func (f *Font) Vertical() bool { return f.vertical }

// Descent is how far glyphs reach below the baseline, in text space units
// (negative).
func (f *Font) Descent() float64 { return f.descent * f.vscale }

// Width returns a glyph's advance in text space units.
func (f *Font) Width(cid int) float64 {
	if w, ok := f.widths[cid]; ok {
		return w * f.hscale
	}
	if f.charWidths != nil {
		if s, ok := f.Unicode(cid); ok {
			if w, ok := f.charWidths[s]; ok {
				return w * f.hscale
			}
		}
	}
	return f.defaultWidth * f.hscale
}

// Disp returns a vertical font's displacement vector for a glyph: vx
// (ok false when the font leaves it to the default, half the font size)
// and vy.
func (f *Font) Disp(cid int) (vx float64, vxOK bool, vy float64) {
	if d, ok := f.disps[cid]; ok {
		return d[0], true, d[1]
	}
	return 0, false, f.defaultDisp[1]
}

// fontName reads the descriptor's FontName as pdfminer does.
func fontName(doc *pdf.Document, desc pdf.Dict) string {
	switch v := doc.Resolve(desc["FontName"]).(type) {
	case pdf.Name:
		return string(v)
	case pdf.String:
		return string(v)
	}
	return "unknown"
}

// initDescriptor sets the metrics a descriptor gives; widths are set apart.
func (f *Font) initDescriptor(doc *pdf.Document, desc pdf.Dict, defaultWidth *float64) {
	f.Name = fontName(doc, desc)
	f.descent, _ = doc.Num(desc["Descent"])
	if defaultWidth != nil {
		f.defaultWidth = *defaultWidth
	} else {
		f.defaultWidth, _ = doc.Num(desc["MissingWidth"])
	}
	f.hscale, f.vscale = 0.001, 0.001
	if f.descent > 0 { // some writers get the sign wrong
		f.descent = -f.descent
	}
}

func loadType1(doc *pdf.Document, spec pdf.Dict) *Font {
	f := &Font{}
	basefont := string(doc.Name(spec["BaseFont"]))
	if basefont == "" {
		basefont = "unknown"
	}
	var desc pdf.Dict
	if m, ok := standardMetrics[basefont]; ok {
		// pdfminer uses the standard metrics, not the file's Widths.
		desc = pdf.Dict{"FontName": pdf.Name(m.name), "Descent": m.descent}
		f.charWidths = m.widths
		f.widths = map[int]float64{}
	} else {
		desc = doc.Dict(spec["FontDescriptor"])
		f.widths = simpleWidths(doc, spec)
	}
	f.initSimple(doc, spec)
	f.initDescriptor(doc, desc, nil)
	if _, hasEnc := spec["Encoding"]; !hasEnc {
		if ff := doc.Stream(doc.Dict(spec["FontDescriptor"])["FontFile"]); ff != nil && f.charWidths == nil {
			if enc := type1Encoding(doc, ff); enc != nil {
				f.encodingU = enc
			}
		}
	}
	return f
}

// simpleWidths reads Widths from FirstChar on. Without Widths every code
// has width 0, as in pdfminer.
func simpleWidths(doc *pdf.Document, spec pdf.Dict) map[int]float64 {
	first, _ := doc.Int(spec["FirstChar"])
	widths := map[int]float64{}
	list := doc.Array(spec["Widths"])
	if list == nil {
		for i := range 256 {
			widths[i+first] = 0
		}
		return widths
	}
	for i, w := range list {
		if v, ok := doc.Num(w); ok {
			widths[i+first] = v
		}
	}
	return widths
}

// initSimple sets a simple font's encoding and ToUnicode map.
func (f *Font) initSimple(doc *pdf.Document, spec pdf.Dict) {
	def := "StandardEncoding"
	if doc.Name(spec["Subtype"]) == "TrueType" {
		def = "WinAnsiEncoding"
	}
	switch enc := doc.Resolve(spec["Encoding"]).(type) {
	case pdf.Dict:
		base := string(doc.Name(enc["BaseEncoding"]))
		if base == "" {
			base = def
		}
		var diffs []any
		for _, d := range doc.Array(enc["Differences"]) {
			switch v := doc.Resolve(d).(type) {
			case int:
				diffs = append(diffs, v)
			case float64:
				diffs = append(diffs, int(v))
			case pdf.Name:
				diffs = append(diffs, string(v))
			}
		}
		f.encodingU = encoding(base, diffs)
	case pdf.Name:
		f.encodingU = encoding(string(enc), nil)
	default:
		f.encodingU = encoding(def, nil)
	}
	if s := doc.Stream(spec["ToUnicode"]); s != nil {
		data, _ := s.Decode()
		f.unicode = parseToUnicode(data)
	}
}

func loadType3(doc *pdf.Document, spec pdf.Dict) *Font {
	f := &Font{widths: simpleWidths(doc, spec)}
	desc := doc.Dict(spec["FontDescriptor"])
	if desc == nil {
		desc = pdf.Dict{"Ascent": 0, "Descent": 0, "FontBBox": spec["FontBBox"]}
	}
	f.initSimple(doc, spec)
	f.initDescriptor(doc, desc, nil)
	var m [6]float64
	for i, v := range doc.Array(spec["FontMatrix"]) {
		if i < 6 {
			m[i], _ = doc.Num(v)
		}
	}
	bbox := rect(doc, desc["FontBBox"])
	f.descent = bbox[1]
	f.hscale, f.vscale = m[0]+m[2], m[1]+m[3]
	return f
}

func rect(doc *pdf.Document, o pdf.Object) [4]float64 {
	var r [4]float64
	a := doc.Array(o)
	if len(a) != 4 {
		return r
	}
	for i, v := range a {
		r[i], _ = doc.Num(v)
	}
	return r
}

func loadCID(doc *pdf.Document, spec pdf.Dict) *Font {
	f := &Font{multibyte: true}
	info := doc.Dict(spec["CIDSystemInfo"])
	str := func(o pdf.Object) string {
		switch v := doc.Resolve(o).(type) {
		case pdf.String:
			return string(v)
		case pdf.Name:
			return string(v)
		}
		return "unknown"
	}
	ordering := str(info["Ordering"])
	coding := strings.TrimSpace(str(info["Registry"])) + "-" + strings.TrimSpace(ordering)

	cmapName := "unknown"
	switch enc := doc.Resolve(spec["Encoding"]).(type) {
	case pdf.Name:
		cmapName = string(enc)
	case *pdf.Stream:
		if n := doc.Name(enc.Dict["CMapName"]); n != "" {
			cmapName = string(n)
		}
	case pdf.Dict:
		if n := doc.Name(enc["CMapName"]); n != "" {
			cmapName = string(n)
		}
	}
	f.cm = predefinedCMap(cmapName)

	desc := doc.Dict(spec["FontDescriptor"])
	switch tu := doc.Resolve(spec["ToUnicode"]).(type) {
	case *pdf.Stream:
		data, _ := tu.Decode()
		f.unicode = parseToUnicode(data)
	case pdf.Name:
		encName := string(doc.Name(spec["Encoding"]))
		if strings.Contains(ordering, "Identity") || strings.Contains(string(tu), "Identity") || strings.Contains(encName, "Identity") {
			f.identityU = true
		}
	case nil:
		switch {
		case coding == "Adobe-Identity" || coding == "Adobe-UCS":
			// CIDs are glyph ids: map them back through the font's cmap.
			if ff := doc.Stream(desc["FontFile2"]); ff != nil {
				if data, err := ff.Decode(); err == nil {
					f.unicode = trueTypeUnicode(data)
				}
			}
		default:
			// A registered collection, such as Adobe-Japan1, has a
			// predefined CID-to-Unicode map.
			if p := loadPredefined("to-unicode-" + coding); p != nil {
				f.unicode = p.unicode[0]
				if f.cm.vertical() {
					f.unicode = p.unicode[1]
				}
			}
		}
	}

	f.vertical = f.cm.vertical()
	var defaultWidth float64
	if f.vertical {
		f.disps = map[int][2]float64{}
		f.widths = map[int]float64{}
		dw2 := doc.Array(spec["DW2"])
		vy, w := 880.0, -1000.0
		if len(dw2) == 2 {
			vy, _ = doc.Num(dw2[0])
			w, _ = doc.Num(dw2[1])
		}
		f.defaultDisp = [2]float64{0, vy}
		readW2(doc, doc.Array(spec["W2"]), f.widths, f.disps)
		defaultWidth = w
	} else {
		f.widths = readW(doc, doc.Array(spec["W"]))
		defaultWidth = 1000
		if v, ok := doc.Num(spec["DW"]); ok {
			defaultWidth = v
		}
	}
	f.initDescriptor(doc, desc, &defaultWidth)
	return f
}

// readW reads a CID font's W array: "c [w1 w2 …]" or "c1 c2 w".
func readW(doc *pdf.Document, a pdf.Array) map[int]float64 {
	widths := map[int]float64{}
	var r []float64
	for _, v := range a {
		switch x := doc.Resolve(v).(type) {
		case pdf.Array:
			if len(r) > 0 {
				first := int(r[len(r)-1])
				for i, w := range x {
					if wv, ok := doc.Num(w); ok {
						widths[first+i] = wv
					}
				}
				r = r[:0]
			}
		case int, float64:
			n, _ := pdf.Num(x)
			r = append(r, n)
			if len(r) == 3 {
				lo, hi := r[0], r[1]
				if lo == float64(int(lo)) && hi == float64(int(hi)) && hi-lo <= 1<<16 {
					for c := int(lo); c <= int(hi); c++ {
						widths[c] = r[2]
					}
				}
				r = r[:0]
			}
		}
	}
	return widths
}

// readW2 reads a vertical CID font's W2 array: "c [w1 vx1 vy1 …]" or
// "c1 c2 w vx vy".
func readW2(doc *pdf.Document, a pdf.Array, widths map[int]float64, disps map[int][2]float64) {
	var r []float64
	for _, v := range a {
		switch x := doc.Resolve(v).(type) {
		case pdf.Array:
			if len(r) > 0 {
				first := int(r[len(r)-1])
				for i := 0; i+2 < len(x); i += 3 {
					w, _ := doc.Num(x[i])
					vx, _ := doc.Num(x[i+1])
					vy, _ := doc.Num(x[i+2])
					widths[first+i/3] = w
					disps[first+i/3] = [2]float64{vx, vy}
				}
				r = r[:0]
			}
		case int, float64:
			n, _ := pdf.Num(x)
			r = append(r, n)
			if len(r) == 5 {
				if r[1]-r[0] <= 1<<16 {
					for c := int(r[0]); c <= int(r[1]); c++ {
						widths[c] = r[2]
						disps[c] = [2]float64{r[3], r[4]}
					}
				}
				r = r[:0]
			}
		}
	}
}

// type1Encoding reads the built-in encoding from the clear-text part of an
// embedded Type 1 font program: "dup code /name put" entries.
func type1Encoding(doc *pdf.Document, ff *pdf.Stream) map[int]string {
	data, err := ff.Decode()
	if err != nil {
		return nil
	}
	if n, ok := doc.Int(ff.Dict["Length1"]); ok && n >= 0 && n < len(data) {
		data = data[:n]
	}
	enc := map[int]string{}
	pdf.Ops(data, func(op pdf.Op) bool {
		if op.Name == "put" && len(op.Args) >= 2 {
			code, ok1 := op.Args[len(op.Args)-2].(int)
			name, ok2 := op.Args[len(op.Args)-1].(pdf.Name)
			if ok1 && ok2 {
				if u, ok := GlyphUnicode(string(name)); ok {
					enc[code] = u
				}
			}
		}
		return true
	})
	return enc
}
