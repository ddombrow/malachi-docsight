package convert

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// Word 97-2003 (.doc, [MS-DOC]): the WordDocument stream holds the text,
// located through the piece table in the table stream (0Table or 1Table);
// paragraph and character properties live in 512-byte FKP pages. docsight
// reads the main text with headings, lists, tables, links, bold and
// italic, and footnotes, endnotes and comments as Markdown footnotes.

// errEncryptedOffice is returned for a password-protected Word or
// PowerPoint 97-2003 file. Unlike a PDF, it is not ErrPasswordRequired: a
// password would not help, as docsight does not decrypt these formats.
var errEncryptedOffice = fmt.Errorf("%w: password-protected; docsight cannot decrypt Office 97-2003 files", ErrUnsupported)

// FibRgFcLcb97 entries (fc, lcb pairs) that docsight uses, by index.
const (
	fibStshf       = 1
	fibPlcffndRef  = 2
	fibPlcffndTxt  = 3
	fibPlcfandRef  = 4
	fibPlcfandTxt  = 5
	fibPlcfBteChpx = 12
	fibPlcfBtePapx = 13
	fibClx         = 33
	fibAtnOwners   = 36
	fibPlcSpaMom   = 40 // floating shapes' anchors in the main text
	fibPlcfendRef  = 46
	fibPlcfendTxt  = 47
	fibPlcftxbxTxt = 56 // text box stories
)

type wordDoc struct {
	main, table []byte
	pieces      []piece
	ccp         [9]int // character counts of the subdocuments, in order
	papx        []papxRun
	chpx        []chpxRun
	styles      []wordStyle          // by style index
	lfo         [][]byte             // list format overrides: each level's number format
	counters    map[int][]int        // numbered lists' counts, by list and level
	part        func(int) (int, int) // a FibRgFcLcb entry: offset and size in the table stream
	root        *cfb.Entry           // the document's storage, holding ObjectPool
}

// piece is a run of text in the piece table: CPs [cp, cpEnd) stored at
// byte offset fc, one byte per character if compressed, else two.
type piece struct {
	cp, cpEnd, fc int
	compressed    bool
}

// papxRun is the paragraph properties of the paragraphs ending in bytes
// [fc, fcEnd) of the WordDocument stream.
type papxRun struct {
	fc, fcEnd int
	istd      int
	inTable   bool
	ttp       bool // the end-of-row mark
	// The list the paragraph is in and its level, if set here rather
	// than by the style.
	ilfo, ilvl       int
	hasIlfo, hasIlvl bool
}

// wordStyle is what docsight reads of a style: its built-in identifier,
// the style it is based on, and the list a paragraph style puts text in.
type wordStyle struct {
	sti, base        int
	ilfo, ilvl       int
	hasIlfo, hasIlvl bool
}

func convertDOC(ctx context.Context, in Input) (Result, error) {
	f, err := cfb.Open(in.Reader, in.Size)
	if err != nil {
		return Result{}, err
	}
	return docFromStorage(ctx, f.Root())
}

// docFromStorage converts a Word document held in a storage: a file's
// root, or an object embedded in another document.
func docFromStorage(ctx context.Context, root *cfb.Entry) (Result, error) {
	w, err := openWordDoc(root)
	if err != nil {
		return Result{}, err
	}
	md := w.markdown(ctx)
	return Result{Markdown: md, Title: summaryTitle(root)}, ctx.Err()
}

func openWordDoc(root *cfb.Entry) (*wordDoc, error) {
	ws := root.Child("WordDocument")
	if ws == nil {
		return nil, errors.New("doc: no WordDocument stream")
	}
	main, err := ws.Read()
	if err != nil {
		return nil, err
	}
	if len(main) < 0x22 || binary.LittleEndian.Uint16(main) != 0xA5EC {
		return nil, errors.New("doc: not a Word 97-2003 document")
	}
	le := binary.LittleEndian
	nFib := le.Uint16(main[2:])
	flags := le.Uint16(main[0x0A:])
	if nFib < 0xC1 && nFib != 0 {
		return nil, fmt.Errorf("%w: Word 6/95 document (only Word 97 and later are read)", ErrUnsupported)
	}
	if flags&0x0100 != 0 {
		return nil, errEncryptedOffice
	}
	tableName := "0Table"
	if flags&0x0200 != 0 {
		tableName = "1Table"
	}
	ts := root.Child(tableName)
	if ts == nil {
		return nil, fmt.Errorf("doc: no %s stream", tableName)
	}
	table, err := ts.Read()
	if err != nil {
		return nil, err
	}
	w := &wordDoc{main: main, table: table, root: root}

	// FibBase (32 bytes), then FibRgW, FibRgLw and FibRgFcLcb, each led
	// by its count.
	p := 32
	csw := int(le.Uint16(main[p:]))
	p += 2 + 2*csw
	if p+2 > len(main) {
		return nil, errors.New("doc: truncated FIB")
	}
	cslw := int(le.Uint16(main[p:]))
	lw := p + 2
	p = lw + 4*cslw
	if cslw < 11 || p+2 > len(main) {
		return nil, errors.New("doc: truncated FIB")
	}
	// ccpText, ccpFtn, ccpHdd, ccpMcr, ccpAtn, ccpEdn, ccpTxbx, ccpHdrTxbx
	for i, idx := range []int{3, 4, 5, 6, 7, 8, 9, 10} {
		w.ccp[i] = int(int32(le.Uint32(main[lw+4*idx:])))
		if w.ccp[i] < 0 {
			w.ccp[i] = 0
		}
	}
	cbRgFcLcb := int(le.Uint16(main[p:]))
	rg := p + 2
	fcLcb := func(i int) (int, int) {
		if i >= cbRgFcLcb || rg+8*i+8 > len(main) {
			return 0, 0
		}
		return int(le.Uint32(main[rg+8*i:])), int(le.Uint32(main[rg+8*i+4:]))
	}
	w.part = fcLcb
	if err := w.readPieces(fcLcb(fibClx)); err != nil {
		return nil, err
	}
	w.readStyles(fcLcb(fibStshf))
	w.readPapx(fcLcb(fibPlcfBtePapx))
	w.readChpx(fcLcb(fibPlcfBteChpx))
	w.readLists()
	return w, nil
}

// readPieces reads the piece table from the Clx: property modifiers
// (clxt 1) are skipped to reach the PlcPcd (clxt 2).
func (w *wordDoc) readPieces(fc, lcb int) error {
	t := w.table
	if fc < 0 || lcb <= 0 || fc+lcb > len(t) {
		return errors.New("doc: no piece table")
	}
	clx := t[fc : fc+lcb]
	p := 0
	for p < len(clx) && clx[p] == 1 {
		if p+3 > len(clx) {
			return errors.New("doc: truncated Clx")
		}
		p += 3 + int(binary.LittleEndian.Uint16(clx[p+1:]))
	}
	if p+5 > len(clx) || clx[p] != 2 {
		return errors.New("doc: no piece table in Clx")
	}
	n := int(binary.LittleEndian.Uint32(clx[p+1:]))
	plc := clx[p+5:]
	if n > len(plc) {
		n = len(plc)
	}
	plc = plc[:n]
	count := (len(plc) - 4) / 12
	for i := range count {
		cp := int(binary.LittleEndian.Uint32(plc[4*i:]))
		cpEnd := int(binary.LittleEndian.Uint32(plc[4*i+4:]))
		pcd := plc[4*(count+1)+8*i:]
		fcRaw := binary.LittleEndian.Uint32(pcd[2:])
		pc := piece{cp: cp, cpEnd: cpEnd, compressed: fcRaw&0x40000000 != 0}
		pc.fc = int(fcRaw & 0x3FFFFFFF)
		if pc.compressed {
			pc.fc /= 2
		}
		if cpEnd > cp {
			w.pieces = append(w.pieces, pc)
		}
	}
	return nil
}

// text returns CPs [from, to) as text.
func (w *wordDoc) text(from, to int) string {
	var b strings.Builder
	dec := charmap.Windows1252.NewDecoder()
	for _, pc := range w.pieces {
		lo, hi := max(from, pc.cp), min(to, pc.cpEnd)
		if lo >= hi {
			continue
		}
		if pc.compressed {
			start, end := pc.fc+(lo-pc.cp), pc.fc+(hi-pc.cp)
			if end > len(w.main) {
				end = len(w.main)
			}
			if start < end {
				s, _ := dec.Bytes(w.main[start:end])
				b.Write(s)
			}
			continue
		}
		start, end := pc.fc+2*(lo-pc.cp), pc.fc+2*(hi-pc.cp)
		if end > len(w.main) {
			end = len(w.main) &^ 1
		}
		if start < end {
			u := make([]uint16, (end-start)/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(w.main[start+2*i:])
			}
			b.WriteString(string(utf16.Decode(u)))
		}
	}
	return b.String()
}

// fcOf returns the byte offset of CP cp in the WordDocument stream.
func (w *wordDoc) fcOf(cp int) (int, bool) {
	for _, pc := range w.pieces {
		if cp >= pc.cp && cp < pc.cpEnd {
			if pc.compressed {
				return pc.fc + (cp - pc.cp), true
			}
			return pc.fc + 2*(cp-pc.cp), true
		}
	}
	return 0, false
}

// readStyles maps each style index to its built-in identifier (sti),
// which says "Heading 1" whatever the document's language.
func (w *wordDoc) readStyles(fc, lcb int) {
	t := w.table
	if fc < 0 || lcb < 4 || fc+lcb > len(t) { // offset 0 is a valid place
		return
	}
	s := t[fc : fc+lcb]
	cbStshi := int(binary.LittleEndian.Uint16(s))
	if 2+cbStshi > len(s) || cbStshi < 4 {
		return
	}
	cstd := int(binary.LittleEndian.Uint16(s[2:]))
	cbBase := int(binary.LittleEndian.Uint16(s[4:])) // the fixed part of each STD
	p := 2 + cbStshi
	for range min(cstd, 4096) {
		if p+2 > len(s) {
			return
		}
		cb := int(binary.LittleEndian.Uint16(s[p:]))
		p += 2
		st := wordStyle{sti: -1, base: -1}
		if cb >= 10 && p+cb <= len(s) {
			w.readStyle(&st, s[p:p+cb], cbBase)
		}
		w.styles = append(w.styles, st)
		p += cb
	}
}

// readStyle reads an STD: its identifier and base style, then, past its
// name, a paragraph style's paragraph properties (the first UPX).
func (w *wordDoc) readStyle(st *wordStyle, d []byte, cbBase int) {
	u16 := func(p int) int { return int(binary.LittleEndian.Uint16(d[p:])) }
	st.sti = u16(0) & 0x0FFF
	stk := u16(2) & 0xF
	if base := u16(2) >> 4; base != 0x0FFF {
		st.base = base
	}
	q := cbBase
	if stk != 1 || cbBase < 10 || q+2 > len(d) { // only paragraph styles
		return
	}
	q += 2 + 2*u16(q) + 2 // the name, and its terminating NUL
	if q+2 > len(d) {
		return
	}
	n := u16(q)
	q += 2
	if n < 2 || q+n > len(d) {
		return
	}
	var run papxRun
	w.applySprms(&run, d[q:q+n]) // the style's index, then its properties
	st.ilfo, st.hasIlfo, st.ilvl, st.hasIlvl = run.ilfo, run.hasIlfo, run.ilvl, run.hasIlvl
}

// readPapx reads every paragraph's properties from the FKP pages the
// PlcfBtePapx lists.
func (w *wordDoc) readPapx(fc, lcb int) {
	t := w.table
	if fc < 0 || lcb < 8 || fc+lcb > len(t) {
		return
	}
	plc := t[fc : fc+lcb]
	n := (len(plc) - 4) / 8
	for i := range n {
		pn := int(binary.LittleEndian.Uint32(plc[4*(n+1)+4*i:]) & 0x3FFFFF)
		off := pn * 512
		if off+512 > len(w.main) {
			continue
		}
		page := w.main[off : off+512]
		crun := int(page[511])
		if 4*(crun+1)+13*crun > 511 {
			continue
		}
		for r := range crun {
			run := papxRun{
				fc:    int(binary.LittleEndian.Uint32(page[4*r:])),
				fcEnd: int(binary.LittleEndian.Uint32(page[4*r+4:])),
			}
			bx := int(page[4*(crun+1)+13*r]) * 2
			if bx > 0 && bx < 511 {
				cb := int(page[bx])
				q := bx + 1
				size := 2*cb - 1
				if cb == 0 && q < 511 {
					size = 2 * int(page[q])
					q++
				}
				if q+size <= 512 && size >= 2 {
					w.applySprms(&run, page[q:q+size])
				}
			}
			w.papx = append(w.papx, run)
		}
	}
	sort.Slice(w.papx, func(a, b int) bool { return w.papx[a].fc < w.papx[b].fc })
}

// applySprms reads a paragraph's style and the properties docsight uses
// from its istd and sprms.
func (w *wordDoc) applySprms(run *papxRun, b []byte) {
	run.istd = int(binary.LittleEndian.Uint16(b))
	for p := 2; p+2 <= len(b); {
		sprm := binary.LittleEndian.Uint16(b[p:])
		p += 2
		size := sprmSize(sprm, b[p:])
		if size < 0 || p+size > len(b) {
			return
		}
		arg := b[p : p+size]
		switch sprm {
		case 0x2416: // sprmPFInTable
			run.inTable = size > 0 && arg[0] != 0
		case 0x2417: // sprmPFTtp
			run.ttp = size > 0 && arg[0] != 0
		case 0x664A: // sprmPItap: table depth
			run.inTable = run.inTable || (size >= 4 && binary.LittleEndian.Uint32(arg) > 0)
		case 0x244B: // sprmPFInnerTableCell
			run.inTable = run.inTable || (size > 0 && arg[0] != 0)
		case 0x244C: // sprmPFInnerTtp
			run.ttp = run.ttp || (size > 0 && arg[0] != 0)
		case 0x460B: // sprmPIlfo: the list
			if size >= 2 {
				run.ilfo, run.hasIlfo = int(int16(binary.LittleEndian.Uint16(arg))), true
			}
		case 0x260A: // sprmPIlvl: the level in it
			if size >= 1 {
				run.ilvl, run.hasIlvl = int(arg[0]), true
			}
		}
		p += size
	}
}

// sprmSize is the size of a sprm's operand, from its spra bits.
func sprmSize(sprm uint16, rest []byte) int {
	switch sprm >> 13 {
	case 0, 1:
		return 1
	case 2, 4, 5:
		return 2
	case 3:
		return 4
	case 7:
		return 3
	}
	// Variable: a size byte, or for these two a 16-bit size.
	if sprm == 0xD608 || sprm == 0xC615 {
		if len(rest) < 2 {
			return -1
		}
		return int(binary.LittleEndian.Uint16(rest)) + 1
	}
	if len(rest) < 1 {
		return -1
	}
	return int(rest[0]) + 1
}

// papxAt returns the properties of the paragraph ending at CP cp.
func (w *wordDoc) papxAt(cp int) papxRun {
	fc, ok := w.fcOf(cp)
	if !ok {
		return papxRun{}
	}
	i := sort.Search(len(w.papx), func(i int) bool { return w.papx[i].fcEnd > fc })
	if i < len(w.papx) && w.papx[i].fc <= fc {
		return w.papx[i]
	}
	return papxRun{}
}

func (w *wordDoc) heading(istd int) int {
	if istd >= 0 && istd < len(w.styles) {
		if s := w.styles[istd].sti; s >= 1 && s <= 9 {
			return s
		}
	}
	return 0
}

// notes collects the footnotes, endnotes and comments cited in the text,
// as Markdown footnote definitions.
type notes struct {
	refs  map[int]string // CP of a reference mark -> its label
	defs  []string
	count int
}

var hyperlinkField = regexp.MustCompile(`(?i)^\s*HYPERLINK\s+(?:\\l\s+)?"([^"]+)"`)

// paragraphs splits CPs [from, to) into paragraphs of formatted spans,
// resolving fields to their shown text (hyperlinks as links) and dropping
// control marks. Each paragraph keeps the CP of its end mark, for its
// properties.
func (w *wordDoc) paragraphs(from, to int, nt *notes) []wordPara {
	raw := []rune(w.text(from, to))
	fmts := w.charFormats(from, to)
	var paras []wordPara
	var cur []span
	var objects, shapes []int
	add := func(s string, cf charFormat) {
		if cf.caps {
			s = strings.ToUpper(s)
		}
		if n := len(cur); n > 0 && cur[n-1].bold == cf.bold && cur[n-1].italic == cf.italic && cur[n-1].link == "" {
			cur[n-1].text += s
			return
		}
		cur = append(cur, span{text: s, bold: cf.bold, italic: cf.italic})
	}
	end := func(cp int, cell bool) {
		paras = append(paras, wordPara{spans: cur, endCP: cp, cellEnd: cell, objects: objects, shapes: shapes})
		cur, objects, shapes = nil, nil, nil
	}
	type field struct {
		instr strings.Builder
		shown bool // past the separator: its result is the text
		start int  // the span its result begins at
	}
	var fields []*field
	cp := from
	fi := 0 // the next character format run
	for _, r := range raw {
		at := cp
		cp++
		for fi < len(fmts) && fmts[fi].cpEnd <= at {
			fi++
		}
		var cf charFormat
		if fi < len(fmts) && fmts[fi].cp <= at {
			cf = fmts[fi].charFormat
		}
		// Deleted text is left out, as in .docx; the marks that give the
		// document its structure stay, so paragraphs, cells and fields
		// still close.
		if cf.deleted && r != 0x0D && r != 0x07 && r != 0x0C && (r < 0x13 || r > 0x15) {
			continue
		}
		if len(fields) > 0 {
			f := fields[len(fields)-1]
			switch r {
			case 0x13: // a nested field begins
				fields = append(fields, &field{})
				continue
			case 0x14:
				f.shown = true
				f.start = len(cur)
				// An EMBED field's separator carries its object's id.
				if cf.ole && !slices.Contains(objects, cf.picLoc) {
					objects = append(objects, cf.picLoc)
				}
				continue
			case 0x15:
				fields = fields[:len(fields)-1]
				if m := hyperlinkField.FindStringSubmatch(f.instr.String()); m != nil && f.shown {
					for i := f.start; i < len(cur); i++ {
						cur[i].link = m[1]
					}
				}
				continue
			}
			if !f.shown {
				f.instr.WriteRune(r)
				continue
			}
		}
		switch r {
		case 0x13:
			fields = append(fields, &field{})
		case 0x0D, 0x07: // paragraph end; a table cell's end
			end(at, r == 0x07)
		case 0x0C: // page or section break
			end(at, false)
		case 0x0B:
			add("\n", charFormat{})
		case 0x09:
			add("\t", cf)
		case 0x1E:
			add("-", cf)
		case 0x02, 0x05: // footnote or endnote reference; comment reference
			if label, ok := nt.refs[at]; ok {
				add("[^"+label+"]", charFormat{})
			}
		case 0x01: // a picture, or (from some writers) an object's anchor
			if cf.ole && !slices.Contains(objects, cf.picLoc) {
				objects = append(objects, cf.picLoc)
			}
		case 0x08: // a floating shape's anchor
			shapes = append(shapes, at)
		case 0x1F, 0x00: // optional hyphen
		default:
			if r >= 0x20 || r == 0x0A {
				add(string(r), cf)
			}
		}
	}
	if len(cur) > 0 {
		end(to-1, false)
	}
	return paras
}

type wordPara struct {
	spans   []span
	endCP   int
	cellEnd bool
	objects []int // embedded objects anchored in the paragraph
	shapes  []int // CPs of floating shapes anchored in the paragraph
}

// formatted renders a paragraph with its bold and italic; plain, without.
func (p wordPara) formatted() string { return strings.TrimSpace(inline(p.spans)) }

func (p wordPara) plain() string {
	var b strings.Builder
	for _, s := range p.spans {
		b.WriteString(s.text)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// charFormat is the character formatting docsight keeps: emphasis, and
// All Caps, which changes the text shown.
type charFormat struct {
	bold, italic, caps bool
	deleted            bool // a tracked deletion: not part of the text
	// An embedded OLE object's anchor: its id names its storage in
	// ObjectPool ("_" and the id).
	ole    bool
	picLoc int
}

type chpxRun struct {
	fc, fcEnd int
	charFormat
}

type cpFormat struct {
	cp, cpEnd int
	charFormat
}

// readChpx reads character properties from the FKP pages the PlcfBteChpx
// lists.
func (w *wordDoc) readChpx(fc, lcb int) {
	t := w.table
	if fc < 0 || lcb < 8 || fc+lcb > len(t) {
		return
	}
	plc := t[fc : fc+lcb]
	n := (len(plc) - 4) / 8
	for i := range n {
		pn := int(binary.LittleEndian.Uint32(plc[4*(n+1)+4*i:]) & 0x3FFFFF)
		off := pn * 512
		if off+512 > len(w.main) {
			continue
		}
		page := w.main[off : off+512]
		crun := int(page[511])
		if 4*(crun+1)+crun > 511 {
			continue
		}
		for r := range crun {
			run := chpxRun{fc: int(binary.LittleEndian.Uint32(page[4*r:])), fcEnd: int(binary.LittleEndian.Uint32(page[4*r+4:]))}
			if o := int(page[4*(crun+1)+r]) * 2; o > 0 && o < 511 {
				cb := int(page[o])
				if o+1+cb <= 511 {
					run.charFormat = chpxFormat(page[o+1 : o+1+cb])
				}
			}
			w.chpx = append(w.chpx, run)
		}
	}
	sort.Slice(w.chpx, func(a, b int) bool { return w.chpx[a].fc < w.chpx[b].fc })
}

// chpxFormat reads bold, italic and caps from a character sprm list.
// Values 1 and 0x81 turn a property on; 0, 0x80 (as the style has it, which
// docsight does not resolve) leave it off.
func chpxFormat(b []byte) charFormat {
	var cf charFormat
	for p := 0; p+2 <= len(b); {
		sprm := binary.LittleEndian.Uint16(b[p:])
		p += 2
		size := sprmSize(sprm, b[p:])
		if size < 0 || p+size > len(b) {
			break
		}
		if size >= 1 {
			on := b[p] == 1 || b[p] == 0x81
			switch sprm {
			case 0x0835: // sprmCFBold
				cf.bold = on
			case 0x0836: // sprmCFItalic
				cf.italic = on
			case 0x083B: // sprmCFCaps
				cf.caps = on
			case 0x0800: // sprmCFRMarkDel
				cf.deleted = on
			case 0x080A: // sprmCFOle2
				cf.ole = on
			case 0x6A03: // sprmCPicLocation
				if size >= 4 {
					cf.picLoc = int(binary.LittleEndian.Uint32(b[p:]))
				}
			}
		}
		p += size
	}
	return cf
}

// charFormats maps the character property runs onto CPs [from, to), in
// CP order.
func (w *wordDoc) charFormats(from, to int) []cpFormat {
	var out []cpFormat
	for _, pc := range w.pieces {
		lo, hi := max(from, pc.cp), min(to, pc.cpEnd)
		if lo >= hi {
			continue
		}
		width := 2
		if pc.compressed {
			width = 1
		}
		fcLo, fcHi := pc.fc+(lo-pc.cp)*width, pc.fc+(hi-pc.cp)*width
		i := sort.Search(len(w.chpx), func(i int) bool { return w.chpx[i].fcEnd > fcLo })
		for ; i < len(w.chpx) && w.chpx[i].fc < fcHi; i++ {
			r := w.chpx[i]
			a, b := max(r.fc, fcLo), min(r.fcEnd, fcHi)
			if a < b && r.charFormat != (charFormat{}) {
				out = append(out, cpFormat{cp: lo + (a-fcLo)/width, cpEnd: lo + (b-fcLo+width-1)/width, charFormat: r.charFormat})
			}
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].cp < out[b].cp })
	return out
}

// markdown renders the main document, then the cited notes.
func (w *wordDoc) markdown(ctx context.Context) string {
	nt := &notes{refs: map[int]string{}}
	// Subdocuments follow the main text in CP order: footnotes, headers,
	// macros, comments, endnotes.
	main := w.ccp[0]
	ftn := main
	atn := ftn + w.ccp[1] + w.ccp[2] + w.ccp[3]
	edn := atn + w.ccp[4]
	w.collectNotes(nt, fibPlcffndRef, fibPlcffndTxt, ftn, "", 2)
	w.collectNotes(nt, fibPlcfendRef, fibPlcfendTxt, edn, "e", 2)
	w.collectNotes(nt, fibPlcfandRef, fibPlcfandTxt, atn, "c", 30)

	boxes := w.textBoxes(edn + w.ccp[5])
	var extras func(p wordPara) []docxBlock
	extras = func(p wordPara) []docxBlock {
		var out []docxBlock
		for _, id := range p.objects {
			st, err := objectPoolEntry(w.root, id)
			if err != nil {
				continue
			}
			if kind, md := embeddedObject(ctx, st); md != "" {
				out = append(out, docxBlock{text: embeddedBlock(kind, md)})
			}
		}
		for _, cp := range p.shapes {
			out = append(out, boxes.at(cp, func(lo, hi int) []docxBlock {
				return w.render(ctx, w.paragraphs(lo, hi, nt), extras)
			})...)
		}
		return out
	}
	blocks := w.render(ctx, w.paragraphs(0, main, nt), extras)
	// Text boxes not anchored to a shape in the text, such as those in a
	// group, follow it.
	blocks = append(blocks, boxes.rest(func(lo, hi int) []docxBlock {
		return w.render(ctx, w.paragraphs(lo, hi, nt), extras)
	})...)
	md := joinDocx(blocks)
	if len(nt.defs) > 0 {
		md += "\n\n" + strings.Join(nt.defs, "\n")
	}
	return md
}

// render lays out paragraphs as Markdown blocks: headings, lists, tables
// and text, each followed by what it anchors (extras).
func (w *wordDoc) render(ctx context.Context, paras []wordPara, extras func(wordPara) []docxBlock) []docxBlock {
	var blocks []docxBlock
	var row []string
	var rows [][]string
	var cell strings.Builder // a cell's paragraphs before its last
	flushRow := func() {
		if len(row) > 0 {
			rows = append(rows, row)
		}
		row = nil
	}
	flushTable := func() {
		flushRow()
		if len(rows) > 0 {
			blocks = append(blocks, docxBlock{text: strings.TrimRight(mdTable(rows), "\n")})
			rows = nil
		}
	}
	prevCellEnd := false
	var tableExtras []docxBlock // what table cells anchor, shown after the table
	for _, p := range paras {
		if ctx.Err() != nil {
			break
		}
		pr := w.papxAt(p.endCP)
		text := p.formatted()
		if pr.inTable || p.cellEnd {
			// The row's end is a cell mark of its own, flagged in its
			// properties; without properties to read, an empty cell mark
			// right after another stands in for it.
			rowEnd := pr.ttp || (len(w.papx) == 0 && p.cellEnd && prevCellEnd && text == "" && cell.Len() == 0)
			prevCellEnd = p.cellEnd
			tableExtras = append(tableExtras, extras(p)...)
			switch {
			case rowEnd:
				flushRow()
			case p.cellEnd:
				row = append(row, strings.TrimSpace(cell.String()+text))
				cell.Reset()
			default:
				cell.WriteString(text + "\n")
			}
			continue
		}
		prevCellEnd = false
		flushTable()
		blocks = append(blocks, tableExtras...)
		tableExtras = nil
		if text == "" {
			blocks = append(blocks, extras(p)...)
			continue
		}
		switch h := w.heading(pr.istd); {
		case h > 0:
			blocks = append(blocks, docxBlock{text: strings.Repeat("#", min(h, 6)) + " " + p.plain()})
		case w.isList(pr):
			item, _ := w.listItem(pr, text)
			blocks = append(blocks, docxBlock{text: item, list: true})
		default:
			blocks = append(blocks, docxBlock{text: text})
		}
		blocks = append(blocks, extras(p)...)
	}
	flushTable()
	blocks = append(blocks, tableExtras...)
	return blocks
}

// collectNotes reads one kind of note: the reference marks' CPs (a PLC
// with data entries of refSize bytes) and the text ranges (a PLC of CPs
// within the subdocument starting at base).
func (w *wordDoc) collectNotes(nt *notes, refIdx, txtIdx, base int, prefix string, refSize int) {
	rfc, rlcb := w.fibPart(refIdx)
	tfc, tlcb := w.fibPart(txtIdx)
	t := w.table
	if rlcb < 4 || tlcb < 8 || rfc+rlcb > len(t) || tfc+tlcb > len(t) {
		return
	}
	ref, txt := t[rfc:rfc+rlcb], t[tfc:tfc+tlcb]
	n := (len(ref) - 4) / (4 + refSize)
	m := len(txt)/4 - 1
	for i := 0; i < n && i < m; i++ {
		refCP := int(binary.LittleEndian.Uint32(ref[4*i:]))
		lo := base + int(binary.LittleEndian.Uint32(txt[4*i:]))
		hi := base + int(binary.LittleEndian.Uint32(txt[4*i+4:]))
		var parts []string
		for _, p := range w.paragraphs(lo, hi, &notes{}) {
			if s := p.formatted(); s != "" {
				parts = append(parts, s)
			}
		}
		nt.count++
		label := prefix + fmt.Sprint(nt.count)
		nt.refs[refCP] = label
		nt.defs = append(nt.defs, "[^"+label+"]: "+strings.Join(parts, " "))
	}
}

func (w *wordDoc) fibPart(i int) (int, int) {
	if w.part == nil {
		return 0, 0
	}
	return w.part(i)
}
