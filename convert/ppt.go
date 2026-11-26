package convert

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// PowerPoint 97-2003 (.ppt, [MS-PPT]): the "PowerPoint Document" stream is
// a tree of records. The current edit's persist directory maps object ids
// to offsets; the document's slide list gives the slides in order, and each
// slide's drawing holds its shapes, whose text is in text atoms there or,
// for placeholders, in the slide list. docsight renders slides as it does
// PPTX: a marker per slide, the title as a heading, then the other text in
// reading order, then the speaker notes.

// Record types docsight reads.
const (
	rtDocument         = 0x03E8
	rtSlide            = 0x03EE
	rtSlideAtom        = 0x03EF
	rtNotes            = 0x03F0
	rtSlidePersistAtom = 0x03F3
	rtPPDrawing        = 0x040C
	rtSlideListText    = 0x0FF0
	rtOutlineTextRef   = 0x0F9E
	rtTextHeader       = 0x0F9F
	rtTextChars        = 0x0FA0
	rtTextBytes        = 0x0FA8
	rtUserEdit         = 0x0FF5
	rtPersistDirectory = 0x1772
	rtCryptSession     = 0x2F14
	rtSpContainer      = 0xF004
	rtClientAnchor     = 0xF010
	rtChildAnchor      = 0xF00F
	rtClientTextbox    = 0xF00D
	rtClientData       = 0xF011
	rtExObjList        = 0x0409
	rtExEmbed          = 0x0FCC
	rtExOleObjAtom     = 0x0FC3
	rtExObjRefAtom     = 0x0BC1
	rtExOleObjStg      = 0x1011
)

// Text types of a TextHeaderAtom.
const (
	textTitle       = 0
	textNotes       = 2
	textCenterTitle = 6
)

type pptRecord struct {
	typ      uint16
	instance uint16
	body     []byte
	children []pptRecord
	offset   int
}

// parseRecords reads the records in b, descending into containers.
func parseRecords(b []byte, base, depth int) []pptRecord {
	var out []pptRecord
	for p := 0; p+8 <= len(b) && depth < 32; {
		vi := binary.LittleEndian.Uint16(b[p:])
		typ := binary.LittleEndian.Uint16(b[p+2:])
		n := int(binary.LittleEndian.Uint32(b[p+4:]))
		if n < 0 || p+8+n > len(b) {
			n = len(b) - p - 8 // a record cut short: keep what is there
		}
		r := pptRecord{typ: typ, instance: vi >> 4, body: b[p+8 : p+8+n], offset: base + p}
		if vi&0xF == 0xF {
			r.children = parseRecords(r.body, base+p+8, depth+1)
		}
		out = append(out, r)
		p += 8 + n
	}
	return out
}

// recordAt reads the one record at an offset of the stream.
func recordAt(stream []byte, off int) (pptRecord, bool) {
	if off < 0 || off+8 > len(stream) {
		return pptRecord{}, false
	}
	n := int(binary.LittleEndian.Uint32(stream[off+4:]))
	end := min(off+8+n, len(stream))
	rs := parseRecords(stream[off:end], off, 0)
	if len(rs) == 0 {
		return pptRecord{}, false
	}
	return rs[0], true
}

func (r pptRecord) child(typ uint16) *pptRecord {
	for i := range r.children {
		if r.children[i].typ == typ {
			return &r.children[i]
		}
	}
	return nil
}

func (r pptRecord) walk(fn func(pptRecord) bool) {
	for _, c := range r.children {
		if fn(c) {
			c.walk(fn)
		}
	}
}

// pptText decodes a TextCharsAtom or TextBytesAtom: paragraphs end in \r,
// a line break is \v.
func pptText(r pptRecord) string {
	var s string
	switch r.typ {
	case rtTextChars:
		u := make([]uint16, len(r.body)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(r.body[2*i:])
		}
		s = string(utf16.Decode(u))
	case rtTextBytes:
		rs := make([]rune, len(r.body)) // the low bytes of UTF-16
		for i, c := range r.body {
			rs[i] = rune(c)
		}
		s = string(rs)
	}
	s = strings.NewReplacer("\r", "\n", "\v", "\n", "\x00", "").Replace(s)
	return strings.TrimSpace(s)
}

type pptBlock struct {
	textType int
	text     string
}

type pptShape struct {
	top, left int
	blocks    []pptBlock
	objects   []int // embedded objects shown in the shape, by exObjId
}

func convertPPT(ctx context.Context, in Input) (Result, error) {
	f, err := cfb.Open(in.Reader, in.Size)
	if err != nil {
		return Result{}, err
	}
	return pptFromStorage(ctx, f.Root())
}

// pptFromStorage converts a presentation held in a storage: a file's
// root, or an object embedded in another document.
func pptFromStorage(ctx context.Context, top *cfb.Entry) (Result, error) {
	root := top
	if root.Child("EncryptedSummary") != nil {
		return Result{}, errEncryptedOffice
	}
	// A dual-format file is a PowerPoint 95 presentation with the 97
	// version stored beside it.
	if dual := root.Child("PP97_DUALSTORAGE"); dual != nil && !dual.IsStream {
		root = dual
	}
	ds := root.Child("PowerPoint Document")
	if ds == nil || root.Child("Header") != nil && root == top {
		return Result{}, fmt.Errorf("%w: PowerPoint 95 or earlier (only PowerPoint 97 and later are read)", ErrUnsupported)
	}
	stream, err := ds.Read()
	if err != nil {
		return Result{}, err
	}
	persist := pptPersist(root, stream)
	var doc pptRecord
	ok := false
	if off, found := persist[pptDocRef(root, stream)]; found {
		doc, ok = recordAt(stream, off)
		ok = ok && doc.typ == rtDocument
	}
	if !ok {
		// No usable edit chain: take the document at the top level.
		for _, r := range parseRecords(stream, 0, 0) {
			if r.typ == rtDocument {
				doc, ok = r, true
			}
		}
	}
	if !ok {
		return Result{}, errors.New("ppt: no document record")
	}
	if doc.child(rtCryptSession) != nil {
		return Result{}, errEncryptedOffice
	}

	// The slide list: each slide's persist id, and the placeholder text
	// that follows it there.
	type slideEntry struct {
		ref   int
		texts []pptBlock
	}
	var slides []slideEntry
	notesText := map[int]*[]pptBlock{} // notes id -> its text in the list
	notesPersist := map[int]int{}      // notes id -> persist id
	for _, list := range doc.children {
		if list.typ != rtSlideListText || (list.instance != 0 && list.instance != 2) {
			continue
		}
		// Each text header opens a text block, even an empty one: shapes
		// refer to blocks by their index within the slide.
		var blocks *[]pptBlock
		for _, c := range list.children {
			switch c.typ {
			case rtSlidePersistAtom:
				blocks = nil
				if len(c.body) < 16 {
					continue
				}
				ref := int(binary.LittleEndian.Uint32(c.body))
				if list.instance == 0 {
					slides = append(slides, slideEntry{ref: ref})
					blocks = &slides[len(slides)-1].texts
				} else {
					id := int(binary.LittleEndian.Uint32(c.body[12:]))
					notesPersist[id] = ref
					blocks = &[]pptBlock{}
					notesText[id] = blocks
				}
			case rtTextHeader:
				if blocks != nil && len(c.body) >= 4 {
					*blocks = append(*blocks, pptBlock{textType: int(binary.LittleEndian.Uint32(c.body))})
				}
			case rtTextChars, rtTextBytes:
				if blocks != nil && len(*blocks) > 0 {
					(*blocks)[len(*blocks)-1].text = pptText(c)
				}
			}
		}
	}

	// Embedded objects: the document's list maps each object's id to the
	// persist id of its stored compound file, zlib-compressed behind its
	// size when the record's instance is 1.
	objectRef := map[int]int{}
	if list := doc.child(rtExObjList); list != nil {
		for _, e := range list.children {
			if e.typ != rtExEmbed {
				continue
			}
			if a := e.child(rtExOleObjAtom); a != nil && len(a.body) >= 20 {
				objectRef[int(binary.LittleEndian.Uint32(a.body[8:]))] = int(binary.LittleEndian.Uint32(a.body[16:]))
			}
		}
	}
	done := map[int]bool{}
	object := func(id int) string {
		ref, ok := objectRef[id]
		if !ok || done[id] {
			return ""
		}
		done[id] = true
		off, ok := persist[ref]
		if !ok {
			return ""
		}
		rec, ok := recordAt(stream, off)
		if !ok || rec.typ != rtExOleObjStg {
			return ""
		}
		data := rec.body
		if rec.instance == 1 && len(data) > 4 {
			var err error
			if data, err = inflateZlib(data[4:], int(binary.LittleEndian.Uint32(data))); err != nil {
				return ""
			}
		}
		if kind, md := embeddedBytes(ctx, data); md != "" {
			return embeddedBlock(kind, md)
		}
		return ""
	}

	var out []string
	for i, sl := range slides {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		var shapes []pptShape
		notesID := -1
		if off, found := persist[sl.ref]; found {
			if rec, ok := recordAt(stream, off); ok && rec.typ == rtSlide {
				shapes = pptShapes(rec, sl.texts)
				if a := rec.child(rtSlideAtom); a != nil && len(a.body) >= 20 {
					notesID = int(binary.LittleEndian.Uint32(a.body[16:]))
				}
			}
		}
		if len(shapes) == 0 && len(sl.texts) > 0 {
			shapes = []pptShape{{blocks: sl.texts}} // text only in the slide list
		}
		md := pptSlideMarkdown(shapes, object)
		var notes []pptBlock
		if b := notesText[notesID]; b != nil {
			notes = *b
		}
		if len(notes) == 0 && notesID > 0 {
			if off, found := persist[notesPersist[notesID]]; found {
				if rec, ok := recordAt(stream, off); ok && rec.typ == rtNotes {
					for _, s := range pptShapes(rec, nil) {
						notes = append(notes, s.blocks...)
					}
				}
			}
		}
		var nt []string
		for _, b := range notes {
			if b.textType == textNotes && b.text != "" {
				nt = append(nt, b.text)
			}
		}
		if len(nt) > 0 {
			md = joinBlocks([]string{md, "### Notes:\n" + strings.Join(nt, "\n")})
		}
		out = append(out, fmt.Sprintf("<!-- Slide number: %d -->\n%s", i+1, md))
	}
	return Result{Markdown: strings.Join(out, "\n\n"), Title: summaryTitle(top)}, nil
}

// pptShapes collects the text of a slide's or notes page's shapes, with
// their positions. A placeholder's text may be a reference into the slide
// list's texts (an OutlineTextRefAtom).
func pptShapes(container pptRecord, listTexts []pptBlock) []pptShape {
	var shapes []pptShape
	drawing := container.child(rtPPDrawing)
	if drawing == nil {
		return nil
	}
	drawing.walk(func(r pptRecord) bool {
		if r.typ != rtSpContainer {
			return true // descend through group and drawing containers
		}
		var sh pptShape
		if a := r.child(rtClientAnchor); a != nil {
			sh.top, sh.left = anchorPos(a.body)
		} else if a := r.child(rtChildAnchor); a != nil && len(a.body) >= 16 {
			sh.left, sh.top = int(int32(binary.LittleEndian.Uint32(a.body))), int(int32(binary.LittleEndian.Uint32(a.body[4:])))
		}
		if tb := r.child(rtClientTextbox); tb != nil {
			textType := 1
			for _, c := range tb.children {
				switch c.typ {
				case rtTextHeader:
					if len(c.body) >= 4 {
						textType = int(binary.LittleEndian.Uint32(c.body))
					}
				case rtTextChars, rtTextBytes:
					if t := pptText(c); t != "" {
						sh.blocks = append(sh.blocks, pptBlock{textType: textType, text: t})
					}
				case rtOutlineTextRef:
					if len(c.body) >= 4 {
						if i := int(binary.LittleEndian.Uint32(c.body)); i < len(listTexts) {
							sh.blocks = append(sh.blocks, listTexts[i])
						}
					}
				}
			}
		}
		if cd := r.child(rtClientData); cd != nil {
			if ref := cd.child(rtExObjRefAtom); ref != nil && len(ref.body) >= 4 {
				sh.objects = append(sh.objects, int(binary.LittleEndian.Uint32(ref.body)))
			}
		}
		if len(sh.blocks) > 0 || len(sh.objects) > 0 {
			shapes = append(shapes, sh)
		}
		return true // a group's own container holds further shapes
	})
	slices.SortStableFunc(shapes, func(a, b pptShape) int {
		if a.top != b.top {
			return a.top - b.top
		}
		return a.left - b.left
	})
	return shapes
}

// anchorPos reads a ClientAnchor: four 16-bit or, in a large anchor, four
// 32-bit values (top, left, right, bottom).
func anchorPos(b []byte) (top, left int) {
	switch {
	case len(b) >= 16:
		return int(int32(binary.LittleEndian.Uint32(b))), int(int32(binary.LittleEndian.Uint32(b[4:])))
	case len(b) >= 8:
		return int(int16(binary.LittleEndian.Uint16(b))), int(int16(binary.LittleEndian.Uint16(b[2:])))
	}
	return 0, 0
}

func pptSlideMarkdown(shapes []pptShape, object func(id int) string) string {
	var blocks []string
	for _, sh := range shapes {
		for _, b := range sh.blocks {
			switch {
			case b.text == "":
			case b.textType == textNotes:
				// Notes text on a slide belongs to its notes page.
			case b.textType == textTitle || b.textType == textCenterTitle:
				blocks = append(blocks, "# "+strings.Join(strings.Fields(b.text), " "))
			default:
				blocks = append(blocks, b.text)
			}
		}
		for _, id := range sh.objects {
			if md := object(id); md != "" {
				blocks = append(blocks, md)
			}
		}
	}
	return joinBlocks(blocks)
}

// pptPersist reads the persist directory of the current edit and the
// edits before it, the newest offset for each object id winning.
func pptPersist(root *cfb.Entry, stream []byte) map[int]int {
	out := map[int]int{}
	off, ok := pptCurrentEdit(root)
	seen := map[int]bool{}
	for ok && !seen[off] && len(seen) < 1024 {
		seen[off] = true
		edit, found := recordAt(stream, off)
		if !found || edit.typ != rtUserEdit || len(edit.body) < 16 {
			break
		}
		dirOff := int(binary.LittleEndian.Uint32(edit.body[12:]))
		if dir, found := recordAt(stream, dirOff); found && dir.typ == rtPersistDirectory {
			b := dir.body
			for p := 0; p+4 <= len(b); {
				v := binary.LittleEndian.Uint32(b[p:])
				id, n := int(v&0xFFFFF), int(v>>20)
				p += 4
				for k := 0; k < n && p+4 <= len(b); k++ {
					if _, done := out[id+k]; !done {
						out[id+k] = int(binary.LittleEndian.Uint32(b[p:]))
					}
					p += 4
				}
			}
		}
		prev := int(binary.LittleEndian.Uint32(edit.body[8:]))
		off, ok = prev, prev > 0
	}
	return out
}

// pptCurrentEdit reads the offset of the current UserEditAtom from the
// "Current User" stream.
func pptCurrentEdit(root *cfb.Entry) (int, bool) {
	s := root.Child("Current User")
	if s == nil {
		return 0, false
	}
	b, err := s.Read()
	if err != nil || len(b) < 20 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint32(b[16:])), true
}

// pptDocRef is the document's persist id, from the current edit.
func pptDocRef(root *cfb.Entry, stream []byte) int {
	off, ok := pptCurrentEdit(root)
	if !ok {
		return -1
	}
	edit, found := recordAt(stream, off)
	if !found || edit.typ != rtUserEdit || len(edit.body) < 20 {
		return -1
	}
	return int(binary.LittleEndian.Uint32(edit.body[16:]))
}
