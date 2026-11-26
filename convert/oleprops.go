package convert

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// summaryTitle reads the document title from an OLE file's
// "\x05SummaryInformation" property set ([MS-OLEPS]), which Word, Excel
// and PowerPoint 97-2003 files carry. It returns "" when there is none.
func summaryTitle(root *cfb.Entry) string {
	s := root.Child("\x05SummaryInformation")
	if s == nil {
		return ""
	}
	b, err := s.Read()
	if err != nil || len(b) < 48 {
		return ""
	}
	le := binary.LittleEndian
	sec := int(le.Uint32(b[44:])) // the first section's offset
	if sec+8 > len(b) {
		return ""
	}
	n := int(le.Uint32(b[sec+4:]))
	codepage := 1252
	var title []byte
	var titleType uint32
	for i := range min(n, 1024) {
		e := sec + 8 + 8*i
		if e+8 > len(b) {
			break
		}
		id, off := le.Uint32(b[e:]), sec+int(le.Uint32(b[e+4:]))
		if off+8 > len(b) {
			continue
		}
		typ := le.Uint32(b[off:])
		switch {
		case id == 1 && typ == 2: // PIDSI_CODEPAGE, VT_I2
			codepage = int(int16(le.Uint16(b[off+4:])))
		case id == 2 && (typ == 0x1E || typ == 0x1F): // PIDSI_TITLE, a string
			count := int(le.Uint32(b[off+4:]))
			size := count
			if typ == 0x1F {
				size *= 2
			}
			if off+8+size <= len(b) {
				title, titleType = b[off+8:off+8+size], typ
			}
		}
	}
	if title == nil {
		return ""
	}
	var t string
	if titleType == 0x1F || codepage == 1200 {
		u := make([]uint16, len(title)/2)
		for i := range u {
			u[i] = le.Uint16(title[2*i:])
		}
		t = string(utf16.Decode(u))
	} else {
		t = decodeCodepage(title, codepage)
	}
	return strings.TrimSpace(strings.TrimRight(t, "\x00"))
}
