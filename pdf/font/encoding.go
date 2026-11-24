package font

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// GlyphUnicode maps an Adobe glyph name to Unicode: a name in the Adobe
// glyph list, "uniXXXX…" or "uXXXX[XX]", or ligature components joined by
// "_". Suffixes after "." are ignored.
func GlyphUnicode(name string) (string, bool) {
	name, _, _ = strings.Cut(name, ".")
	if parts := strings.Split(name, "_"); len(parts) > 1 {
		var b strings.Builder
		for _, p := range parts {
			s, ok := GlyphUnicode(p)
			if !ok {
				return "", false
			}
			b.WriteString(s)
		}
		return b.String(), true
	}
	if s, ok := glyphNames[name]; ok {
		return s, true
	}
	// pdfminer strips the characters u, n and i from both ends, which for
	// well-formed names is the same as removing the prefix.
	if strings.HasPrefix(name, "uni") {
		hex := strings.Trim(name, "uni")
		if len(hex) > 0 && len(hex)%4 == 0 && isHex(hex) {
			var b strings.Builder
			for i := 0; i < len(hex); i += 4 {
				v, _ := strconv.ParseUint(hex[i:i+4], 16, 32)
				if v >= 0xD800 && v < 0xE000 {
					return "", false
				}
				b.WriteRune(rune(v))
			}
			return b.String(), true
		}
	} else if strings.HasPrefix(name, "u") {
		hex := strings.Trim(name, "u")
		if len(hex) >= 4 && len(hex) <= 6 && isHex(hex) {
			v, _ := strconv.ParseUint(hex, 16, 32)
			if (v >= 0xD800 && v < 0xE000) || v > 0x10FFFF {
				return "", false
			}
			return string(rune(v)), true
		}
	}
	return "", false
}

func isHex(s string) bool {
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// encodings maps a simple font's codes to Unicode, by encoding name.
var encodings = func() map[string]map[int]string {
	std, mac, win, pdfdoc := map[int]string{}, map[int]string{}, map[int]string{}, map[int]string{}
	for _, e := range latinEncoding {
		u, ok := GlyphUnicode(e.name)
		if !ok {
			continue
		}
		if e.std != 0 {
			std[e.std] = u
		}
		if e.mac != 0 {
			mac[e.mac] = u
		}
		if e.win != 0 {
			win[e.win] = u
		}
		if e.pdf != 0 {
			pdfdoc[e.pdf] = u
		}
	}
	return map[string]map[int]string{
		"StandardEncoding": std,
		"MacRomanEncoding": mac,
		"WinAnsiEncoding":  win,
		"PDFDocEncoding":   pdfdoc,
	}
}()

// encoding returns a copy of the named encoding (StandardEncoding when the
// name is unknown) with differences applied: a code followed by the glyph
// names of it and the codes after it.
func encoding(name string, diffs []any) map[int]string {
	base, ok := encodings[name]
	if !ok {
		base = encodings["StandardEncoding"]
	}
	out := make(map[int]string, len(base))
	for k, v := range base {
		out[k] = v
	}
	code := 0
	for _, d := range diffs {
		switch v := d.(type) {
		case int:
			code = v
		case string:
			if u, ok := GlyphUnicode(v); ok {
				out[code] = u
			}
			code++
		}
	}
	return out
}

// utf16BE decodes UTF-16BE, dropping what does not decode (an odd byte, an
// unpaired surrogate) as Python's "ignore" does.
func utf16BE(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	var out []rune
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch {
		case c >= 0xD800 && c < 0xDC00 && i+1 < len(u) && u[i+1] >= 0xDC00 && u[i+1] < 0xE000:
			out = append(out, utf16.DecodeRune(rune(c), rune(u[i+1])))
			i++
		case c >= 0xD800 && c < 0xE000:
			// unpaired surrogate: dropped
		default:
			out = append(out, rune(c))
		}
	}
	return string(out)
}
