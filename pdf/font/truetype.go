package font

import "encoding/binary"

// trueTypeUnicode builds a CID-to-Unicode map from an embedded TrueType
// font's Unicode cmap subtables, taking CIDs to be glyph ids, for CID fonts
// with no ToUnicode map. It returns nil when the font has no usable cmap.
// Like pdfminer, it reads formats 0, 2, 4, 6, 10 and 12, and later subtables
// and later codes for a glyph win.
func trueTypeUnicode(data []byte) (m toUnicode) {
	defer func() { recover() }() // a truncated table: keep what was read
	u16 := func(off int) int { return int(binary.BigEndian.Uint16(data[off:])) }
	u32 := func(off int) int { return int(binary.BigEndian.Uint32(data[off:])) }
	ntables := u16(4)
	base := -1
	for i := range ntables {
		rec := 12 + 16*i
		if string(data[rec:rec+4]) == "cmap" {
			base = u32(rec + 8)
		}
	}
	if base < 0 {
		return nil
	}
	// char -> gid, remembering the order chars were first seen: pdfminer
	// builds this dict across all subtables, then maps each gid to its
	// chars in that order.
	char2gid := map[int]int{}
	var order []int
	add := func(char, gid int) {
		if _, seen := char2gid[char]; !seen {
			order = append(order, char)
		}
		char2gid[char] = gid
	}
	defer func() {
		m = toUnicode{}
		for _, char := range order {
			if char >= 0xD800 && char < 0xE000 || char > 0x10FFFF {
				continue
			}
			gid, u := char2gid[char], string(rune(char))
			if u == "\u00a0" && m[gid] == " " {
				continue
			}
			m[gid] = u
		}
		if len(m) == 0 {
			m = nil
		}
	}()
	nsub := u16(base + 2)
	for i := range nsub {
		rec := base + 4 + 8*i
		platform, enc, off := u16(rec), u16(rec+2), u32(rec+4)
		if !(platform == 0 || platform == 3 && (enc == 1 || enc == 10)) {
			continue
		}
		p := base + off
		switch u16(p) {
		case 0:
			for c := range 256 {
				add(c, int(data[p+6+c]))
			}
		case 2:
			keys := make([]int, 256)
			firstbytes := make([]int, 8192)
			maxKey := 0
			for i := range 256 {
				keys[i] = u16(p + 6 + 2*i)
				firstbytes[keys[i]/8] = i
				maxKey = max(maxKey, keys[i])
			}
			h := p + 6 + 512
			for i := range maxKey/8 + 1 {
				hp := h + 8*i
				firstcode, count := u16(hp), u16(hp+2)
				delta := int(int16(u16(hp + 4)))
				pos := hp + 6 + u16(hp+6)
				if count == 0 {
					continue
				}
				first := firstcode + firstbytes[i]<<8
				for c := range count {
					gid := u16(pos + 2*c)
					if gid != 0 {
						gid += delta
					}
					add(first+c, gid)
				}
			}
		case 4:
			seg := u16(p+6) / 2
			ends := p + 14
			starts := ends + 2*seg + 2
			deltas := starts + 2*seg
			ranges := deltas + 2*seg
			for s := range seg {
				ec, sc := u16(ends+2*s), u16(starts+2*s)
				idd := int(int16(u16(deltas + 2*s)))
				idr := u16(ranges + 2*s)
				for c := sc; c <= ec; c++ {
					if idr != 0 {
						b := u16(ranges + 2*s + idr + 2*(c-sc))
						add(c, (b+idd)&0xFFFF)
					} else {
						add(c, (c+idd)&0xFFFF)
					}
				}
			}
		case 6:
			first, count := u16(p+6), u16(p+8)
			for i := range count {
				add(first+i, u16(p+10+2*i))
			}
		case 10:
			start, count := u32(p+12), u32(p+16)
			for i := range min(count, 1<<20) {
				add(start+i, u16(p+20+2*i))
			}
		case 12:
			groups := u32(p + 12)
			for g := range min(groups, 1<<20) {
				gp := p + 16 + 12*g
				sc, ec, gid := u32(gp), u32(gp+4), u32(gp+8)
				for c := sc; c <= ec && c-sc < 1<<20; c++ {
					add(c, gid)
					gid++
				}
			}
		}
	}
	return nil // set by the deferred conversion
}
