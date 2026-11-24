package font

import (
	"encoding/binary"

	"github.com/ddombrow/malachi-docsight/pdf"
)

// cmap turns a CID font's string bytes into CIDs.
type cmap interface {
	decode(b []byte) []int
	vertical() bool
}

// identityCMap reads two bytes per CID (Identity-H/V), or one
// (OneByteIdentityH/V).
type identityCMap struct {
	oneByte bool
	vert    bool
}

func (c identityCMap) decode(b []byte) []int {
	if c.oneByte {
		out := make([]int, len(b))
		for i, x := range b {
			out[i] = int(x)
		}
		return out
	}
	out := make([]int, len(b)/2)
	for i := range out {
		out[i] = int(binary.BigEndian.Uint16(b[2*i:]))
	}
	return out
}

func (c identityCMap) vertical() bool { return c.vert }

// emptyCMap is what pdfminer uses for a CMap it does not know: it decodes
// nothing.
type emptyCMap struct{}

func (emptyCMap) decode([]byte) []int { return nil }
func (emptyCMap) vertical() bool      { return false }

func predefinedCMap(name string) cmap {
	switch name {
	case "Identity-H", "DLIdent-H":
		return identityCMap{}
	case "Identity-V", "DLIdent-V":
		return identityCMap{vert: true}
	case "OneByteIdentityH":
		return identityCMap{oneByte: true}
	case "OneByteIdentityV":
		return identityCMap{oneByte: true, vert: true}
	}
	if p := loadPredefined(name); p != nil && len(p.cmap.leaves) > 0 {
		return p.cmap
	}
	return emptyCMap{}
}

// toUnicode is a ToUnicode CMap: CID to text.
type toUnicode map[int]string

// parseToUnicode reads a ToUnicode CMap stream as pdfminer's CMapParser
// does, including its handling of malformed entries.
func parseToUnicode(data []byte) toUnicode {
	m := toUnicode{}
	add := func(cid int, code pdf.Object) {
		var u string
		switch v := code.(type) {
		case pdf.Name:
			s, ok := GlyphUnicode(string(v))
			if !ok {
				return
			}
			u = s
		case pdf.String:
			u = utf16BE([]byte(v))
		case int:
			u = string(rune(v))
		default:
			return
		}
		// A no-break space does not replace a space already mapped.
		if u == " " && m[cid] == " " {
			return
		}
		m[cid] = u
	}
	inCMap := true
	pdf.Ops(data, func(op pdf.Op) bool {
		switch op.Name {
		case "begincmap":
			inCMap = true
		case "endcmap":
			inCMap = false
		}
		if !inCMap {
			return true
		}
		switch op.Name {
		case "endbfchar":
			for i := 0; i+1 < len(op.Args); i += 2 {
				src, ok1 := op.Args[i].(pdf.String)
				dst, ok2 := op.Args[i+1].(pdf.String)
				if ok1 && ok2 {
					add(unpack([]byte(src)), dst)
				}
			}
		case "endbfrange":
			for i := 0; i+2 < len(op.Args); i += 3 {
				lo, ok1 := op.Args[i].(pdf.String)
				hi, ok2 := op.Args[i+1].(pdf.String)
				if !ok1 || !ok2 || len(lo) != len(hi) {
					continue
				}
				start, end := unpack([]byte(lo)), unpack([]byte(hi))
				if end-start > 1<<16 {
					continue
				}
				switch dst := op.Args[i+2].(type) {
				case pdf.Array:
					for j, v := range dst {
						if start+j > end {
							break
						}
						add(start+j, v)
					}
				case pdf.String:
					add(start, dst)
					prefix, last := splitLast4([]byte(dst))
					base := unpack(last)
					for j := 1; j <= end-start; j++ {
						add(start+j, pdf.String(append(append([]byte{}, prefix...), pack(base+j, len(last))...)))
					}
				}
			}
		case "endcidrange":
			// pdfminer maps each CID in a cidrange to the code bytes read as
			// UTF-16; kept for fidelity, as it is rare in ToUnicode maps.
			for i := 0; i+2 < len(op.Args); i += 3 {
				lo, ok1 := op.Args[i].(pdf.String)
				hi, ok2 := op.Args[i+1].(pdf.String)
				cid, ok3 := op.Args[i+2].(int)
				if !ok1 || !ok2 || !ok3 || len(lo) != len(hi) {
					continue
				}
				lp, lv := splitLast4([]byte(lo))
				hp, hv := splitLast4([]byte(hi))
				if string(lp) != string(hp) {
					continue
				}
				start, end := unpack(lv), unpack(hv)
				if end-start > 1<<16 {
					continue
				}
				for j := 0; j <= end-start; j++ {
					add(cid+j, pdf.String(append(append([]byte{}, lp...), pack(start+j, len(lv))...)))
				}
			}
		}
		return true
	})
	return m
}

// unpack reads big-endian bytes as an integer.
func unpack(b []byte) int {
	v := 0
	for _, c := range b {
		v = v<<8 | int(c)
	}
	return v
}

func pack(v, n int) []byte {
	out := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		out[i] = byte(v)
		v >>= 8
	}
	return out
}

// splitLast4 splits off the last (up to) four bytes, which a range
// increments, from a prefix it keeps.
func splitLast4(b []byte) (prefix, last []byte) {
	if len(b) <= 4 {
		return nil, b
	}
	return b[:len(b)-4], b[len(b)-4:]
}
