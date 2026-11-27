package convert

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Word 97-2003 lists. A paragraph in a list names a list format override
// (its ilfo, 1-based into PlfLfo) and a level (ilvl), set on the paragraph
// or inherited from its style. The override names a list (LSTF, in PlfLst)
// by its id, and the list's levels (LVL, which follow the LSTFs) give each
// level's number format: decimal, letters and roman numerals are numbered
// lists, the bullet format a bulleted one.

const (
	fibPlfLst = 73
	fibPlfLfo = 74

	nfcBullet = 23
	nfcNone   = 255
)

// readLists reads, for each list format override, its levels' number
// formats.
func (w *wordDoc) readLists() {
	t := w.table
	u16 := func(p int) int { return int(binary.LittleEndian.Uint16(t[p:])) }
	fc, lcb := w.fibPart(fibPlfLst)
	if fc < 0 || lcb < 2 || fc+lcb > len(t) {
		return
	}
	const lstf, lvlf = 28, 28
	n := int(int16(u16(fc)))
	if n <= 0 || n > 4096 || fc+2+lstf*n > len(t) {
		return
	}
	formats := map[uint32][]byte{} // a list's id -> its levels' formats
	off := fc + 2 + lstf*n         // the levels, list by list
	for i := range n {
		l := fc + 2 + lstf*i
		id := binary.LittleEndian.Uint32(t[l:])
		levels := 9
		if t[l+26]&1 != 0 { // fSimpleList
			levels = 1
		}
		var nfc []byte
		for range levels {
			if off+lvlf > len(t) {
				break
			}
			nfc = append(nfc, t[off+4])
			off += lvlf + int(t[off+25]) + int(t[off+24]) // then its PAPX and CHPX
			if off+2 > len(t) {
				break
			}
			off += 2 + 2*u16(off) // and the number's text
		}
		formats[id] = nfc
	}

	fc, lcb = w.fibPart(fibPlfLfo)
	if fc < 0 || lcb < 4 || fc+lcb > len(t) {
		return
	}
	const lfo = 16
	m := int(binary.LittleEndian.Uint32(t[fc:]))
	if m < 0 || m > 32768 || fc+4+lfo*m > len(t) {
		return
	}
	w.lfo = make([][]byte, m)
	for i := range m {
		w.lfo[i] = formats[binary.LittleEndian.Uint32(t[fc+4+lfo*i:])]
	}
}

// listItem renders a paragraph as an item of its list, numbered or
// bulleted and indented by level, the way .docx lists are; ok is false if
// the paragraph is not in a list.
func (w *wordDoc) listItem(pr papxRun, text string) (string, bool) {
	ilfo, ilvl, ok := w.listOf(pr)
	if !ok {
		return "", false
	}
	indent := strings.Repeat("    ", ilvl)
	numbered := false
	if ilfo-1 < len(w.lfo) {
		if f := w.lfo[ilfo-1]; ilvl < len(f) {
			numbered = f[ilvl] != nfcBullet && f[ilvl] != nfcNone
		}
	}
	if !numbered {
		return indent + "- " + text, true
	}
	if w.counters == nil {
		w.counters = map[int][]int{}
	}
	counts := w.counters[ilfo]
	for len(counts) <= ilvl {
		counts = append(counts, 0)
	}
	counts[ilvl]++
	for i := ilvl + 1; i < len(counts); i++ {
		counts[i] = 0 // a deeper list restarts after a shallower item
	}
	w.counters[ilfo] = counts
	return fmt.Sprintf("%s%d. %s", indent, counts[ilvl], text), true
}

func (w *wordDoc) isList(pr papxRun) bool {
	_, _, ok := w.listOf(pr)
	return ok
}

// listOf finds a paragraph's list and level, from the paragraph or else
// its style and the styles that is based on.
func (w *wordDoc) listOf(pr papxRun) (ilfo, ilvl int, ok bool) {
	ilfo, hasIlfo := pr.ilfo, pr.hasIlfo
	ilvl, hasIlvl := pr.ilvl, pr.hasIlvl
	for istd, i := pr.istd, 0; i < 10 && istd >= 0 && istd < len(w.styles) && !(hasIlfo && hasIlvl); i++ {
		s := w.styles[istd]
		if !hasIlfo && s.hasIlfo {
			ilfo, hasIlfo = s.ilfo, true
		}
		if !hasIlvl && s.hasIlvl {
			ilvl, hasIlvl = s.ilvl, true
		}
		istd = s.base
	}
	// ilfo 0 is "not in a list"; 0xF801 (as a signed 16-bit -2047) turns
	// off a style's list.
	if !hasIlfo || ilfo <= 0 {
		return 0, 0, false
	}
	return ilfo, min(max(ilvl, 0), 8), true
}
