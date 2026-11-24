package pdf

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
)

// MaxStream bounds how large one stream may decode to, so a small
// compressed stream cannot exhaust memory.
const MaxStream = 256 << 20

var errTooLarge = fmt.Errorf("pdf: stream decodes to more than %d MB", MaxStream>>20)

// Raw returns the stream's data as stored, decrypted but not decoded.
func (s *Stream) Raw() []byte {
	if s.doc != nil && s.doc.crypt != nil && s.ref != (Ref{}) {
		return s.doc.crypt.decryptStream(s)
	}
	return s.raw
}

// imageFilters encode image data, which text extraction never needs.
var imageFilters = map[Name]bool{
	"DCTDecode": true, "DCT": true, "JPXDecode": true, "JBIG2Decode": true,
	"CCITTFaxDecode": true, "CCF": true,
}

// ErrImageData is returned when a stream is encoded with an image filter,
// whose data this package does not decode.
var ErrImageData = errors.New("pdf: image-encoded stream")

// Decode returns the stream's data with its filters undone. Data that is
// cut short or damaged decodes as far as it can, as viewers do: a truncated
// Flate stream yields what it held.
func (s *Stream) Decode() ([]byte, error) {
	data := s.Raw()
	var doc *Document
	if s.doc != nil {
		doc = s.doc
	}
	filters, params := filterList(doc, s.Dict)
	for i, f := range filters {
		var parm Dict
		if i < len(params) {
			parm = resolveDict(doc, params[i])
		}
		var err error
		switch f {
		case "FlateDecode", "Fl":
			data, err = inflate(data)
			if err == nil {
				data, err = predict(data, parm)
			}
		case "LZWDecode", "LZW":
			early := 1
			if v, ok := Int(parm["EarlyChange"]); ok {
				early = v
			}
			data, err = unlzw(data, early)
			if err == nil {
				data, err = predict(data, parm)
			}
		case "ASCIIHexDecode", "AHx":
			data = unhex(data)
		case "ASCII85Decode", "A85":
			data, err = unascii85(data)
		case "RunLengthDecode", "RL":
			data, err = unrunlength(data)
		case "Crypt":
			// Identity crypt filters only; others were applied by Raw.
		default:
			if imageFilters[f] {
				return data, ErrImageData
			}
			return data, fmt.Errorf("pdf: unsupported filter %s", f)
		}
		if err != nil {
			return data, err
		}
	}
	return data, nil
}

func resolveDict(d *Document, o Object) Dict {
	if d != nil {
		return d.Dict(o)
	}
	dict, _ := o.(Dict)
	return dict
}

func filterList(d *Document, dict Dict) ([]Name, []Object) {
	resolve := func(o Object) Object {
		if d != nil {
			return d.Resolve(o)
		}
		return o
	}
	f := resolve(dict["Filter"])
	if f == nil {
		f = resolve(dict["F"])
	}
	p := resolve(dict["DecodeParms"])
	if p == nil {
		p = resolve(dict["DP"])
	}
	var names []Name
	var params []Object
	switch v := f.(type) {
	case Name:
		names = []Name{v}
		params = []Object{p}
	case Array:
		for _, e := range v {
			if n, ok := resolve(e).(Name); ok {
				names = append(names, n)
			}
		}
		if pa, ok := p.(Array); ok {
			params = pa
		} else {
			params = make([]Object, len(names))
			for i := range params {
				params[i] = p
			}
		}
	}
	return names, params
}

// inflate decompresses zlib data, or raw deflate data missing its zlib
// header, keeping what decompressed before any error.
func inflate(data []byte) ([]byte, error) {
	var r io.Reader
	if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
		r = zr
	} else {
		r = flate.NewReader(bytes.NewReader(data))
	}
	out, err := io.ReadAll(io.LimitReader(r, MaxStream+1))
	if len(out) > MaxStream {
		return nil, errTooLarge
	}
	if err != nil && len(out) == 0 && len(data) > 2 {
		// Some writers prepend junk; try raw deflate past the header.
		o2, _ := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(data[2:])), MaxStream+1))
		if len(o2) > MaxStream {
			return nil, errTooLarge
		}
		if len(o2) > 0 {
			return o2, nil
		}
	}
	return out, nil // a damaged tail is not an error
}

// predict undoes a PNG or TIFF predictor.
func predict(data []byte, parm Dict) ([]byte, error) {
	pred, _ := Int(parm["Predictor"])
	if pred <= 1 {
		return data, nil
	}
	colors, bpc, columns := 1, 8, 1
	if v, ok := Int(parm["Colors"]); ok && v > 0 && v < 64 {
		colors = v
	}
	if v, ok := Int(parm["BitsPerComponent"]); ok && v > 0 && v <= 16 {
		bpc = v
	}
	if v, ok := Int(parm["Columns"]); ok && v > 0 && v < 1<<24 {
		columns = v
	}
	bpp := max(1, (colors*bpc+7)/8)
	rowLen := (colors*bpc*columns + 7) / 8
	if pred == 2 { // TIFF
		if bpc != 8 {
			return data, nil
		}
		out := append([]byte(nil), data...)
		for r := 0; r+rowLen <= len(out); r += rowLen {
			for i := bpp; i < rowLen; i++ {
				out[r+i] += out[r+i-bpp]
			}
		}
		return out, nil
	}
	// PNG: each row starts with its filter type.
	out := make([]byte, 0, len(data))
	prev := make([]byte, rowLen)
	for r := 0; r < len(data); r += rowLen + 1 {
		ft := data[r]
		row := make([]byte, rowLen)
		copy(row, data[r+1:min(r+1+rowLen, len(data))])
		for i := range rowLen {
			var a, b, c byte
			if i >= bpp {
				a = row[i-bpp]
				c = prev[i-bpp]
			}
			b = prev[i]
			switch ft {
			case 1:
				row[i] += a
			case 2:
				row[i] += b
			case 3:
				row[i] += byte((int(a) + int(b)) / 2)
			case 4:
				row[i] += paeth(a, b, c)
			}
		}
		out = append(out, row...)
		prev = row
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	}
	return c
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// unlzw decodes LZW as PDF uses it: MSB-first codes from 9 to 12 bits,
// widening one code early unless early is 0.
func unlzw(data []byte, early int) ([]byte, error) {
	var out []byte
	table := make([][]byte, 4096)
	for i := range 256 {
		table[i] = []byte{byte(i)}
	}
	next := 258
	width := 9
	var bitbuf uint32
	nbits := 0
	pos := 0
	var prev []byte
	for {
		for nbits < width && pos < len(data) {
			bitbuf = bitbuf<<8 | uint32(data[pos])
			pos++
			nbits += 8
		}
		if nbits < width {
			break
		}
		code := int(bitbuf>>(nbits-width)) & (1<<width - 1)
		nbits -= width
		switch {
		case code == 256: // clear
			next, width, prev = 258, 9, nil
			continue
		case code == 257: // end
			return out, nil
		}
		var entry []byte
		switch {
		case code < next && table[code] != nil:
			entry = table[code]
		case code == next && prev != nil:
			entry = append(append([]byte(nil), prev...), prev[0])
		default:
			return out, nil // corrupt: keep what decoded
		}
		out = append(out, entry...)
		if len(out) > MaxStream {
			return nil, errTooLarge
		}
		if prev != nil && next < 4096 {
			table[next] = append(append([]byte(nil), prev...), entry[0])
			next++
		}
		prev = entry
		if next+early >= 1<<width && width < 12 {
			width++
		}
	}
	return out, nil
}

func unhex(data []byte) []byte {
	p := &parser{b: append(append([]byte(nil), data...), '>')}
	return []byte(p.hexString())
}

func unascii85(data []byte) ([]byte, error) {
	data = bytes.TrimSpace(data)
	data = bytes.TrimPrefix(data, []byte("<~"))
	if i := bytes.Index(data, []byte("~>")); i >= 0 {
		data = data[:i]
	} else if i := bytes.IndexByte(data, '~'); i >= 0 {
		data = data[:i]
	}
	out := make([]byte, 0, len(data)*4/5)
	var group [5]byte
	n := 0
	flush := func(count int) {
		var v uint32
		for i := range 5 {
			c := byte('u')
			if i < count {
				c = group[i]
			}
			v = v*85 + uint32(c-'!')
		}
		b := []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
		out = append(out, b[:count-1]...)
	}
	for _, c := range data {
		switch {
		case c == 'z' && n == 0:
			out = append(out, 0, 0, 0, 0)
		case c >= '!' && c <= 'u':
			group[n] = c
			n++
			if n == 5 {
				flush(5)
				n = 0
			}
		}
	}
	if n > 1 {
		flush(n)
	}
	return out, nil
}

func unrunlength(data []byte) ([]byte, error) {
	var out []byte
	for i := 0; i < len(data); {
		n := int(data[i])
		i++
		switch {
		case n == 128:
			return out, nil
		case n < 128:
			end := min(i+n+1, len(data))
			out = append(out, data[i:end]...)
			i = end
		default:
			if i < len(data) {
				out = append(out, bytes.Repeat(data[i:i+1], 257-n)...)
				i++
			}
		}
		if len(out) > MaxStream {
			return nil, errTooLarge
		}
	}
	return out, nil
}
