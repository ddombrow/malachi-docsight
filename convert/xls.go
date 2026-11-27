package convert

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"unicode/utf16"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// BIFF record types ([MS-XLS] 2.3) that hold cell values and what they
// need to be read.
const (
	recBOF        = 0x0809
	recEOF        = 0x000A
	recBoundSheet = 0x0085
	recSST        = 0x00FC
	recContinue   = 0x003C
	recLabelSST   = 0x00FD
	recLabel      = 0x0204
	recRString    = 0x00D6
	recNumber     = 0x0203
	recRK         = 0x027E
	recMulRK      = 0x00BD
	recFormula    = 0x0006
	recString     = 0x0207
	recBoolErr    = 0x0205
	recXF         = 0x00E0
	recFormat     = 0x041E
	recDateMode   = 0x0022
	recFilePass   = 0x002F
	recCodePage   = 0x0042
)

type biffRecord struct {
	typ  uint16
	data []byte
	// conts holds the CONTINUE records that follow, which long records
	// (the shared string table above all) are split into.
	conts [][]byte
}

// xls reads a legacy Excel workbook (BIFF8, Excel 97-2003; BIFF5 strings
// are read as the workbook's code page).
type xls struct {
	biff5     bool
	codepage  int
	date1904  bool
	strings   []string
	xfFormats []int          // XF index -> number format id
	formats   map[int]numFmt // number format id -> the format, if the file defines it
}

func convertXLS(ctx context.Context, in Input) (Result, error) {
	f, err := cfb.Open(in.Reader, in.Size)
	if err != nil {
		return Result{}, err
	}
	return xlsFromStorage(ctx, f.Root())
}

// xlsFromStorage converts a workbook held in a storage: a file's root, or
// an object embedded in another document (a chart's data, a pasted sheet).
func xlsFromStorage(ctx context.Context, root *cfb.Entry) (Result, error) {
	stream := root.Child("Workbook")
	if stream == nil {
		stream = root.Child("Book")
	}
	if stream == nil {
		return Result{}, errors.New("xls: no Workbook stream")
	}
	data, err := stream.Read()
	if err != nil {
		return Result{}, err
	}
	recs := readBIFF(data)
	x := &xls{formats: map[int]numFmt{}}
	type sheet struct {
		name   string
		offset int
	}
	var sheets []sheet
	// The workbook globals come first, up to the first EOF.
	for _, r := range recs {
		d := r.data
		switch r.typ {
		case recBOF:
			if len(d) >= 2 && binary.LittleEndian.Uint16(d) < 0x0600 {
				x.biff5 = true
			}
		case recFilePass:
			return Result{}, errors.New("xls: workbook is password-protected")
		case recCodePage:
			if len(d) >= 2 {
				x.codepage = int(binary.LittleEndian.Uint16(d))
			}
		case recDateMode:
			x.date1904 = len(d) >= 2 && binary.LittleEndian.Uint16(d) == 1
		case recXF:
			if len(d) >= 4 {
				x.xfFormats = append(x.xfFormats, int(binary.LittleEndian.Uint16(d[2:])))
			}
		case recFormat:
			if len(d) >= 4 {
				code, _ := x.longString(d[2:])
				x.formats[int(binary.LittleEndian.Uint16(d))] = parseNumFmt(code)
			}
		case recSST:
			x.strings = x.sst(r)
		case recBoundSheet:
			if len(d) >= 8 && d[5] == 0 { // a worksheet, not a chart or macro sheet
				name, _ := x.shortString(d[6:])
				sheets = append(sheets, sheet{name, int(binary.LittleEndian.Uint32(d))})
			}
		}
		if r.typ == recEOF {
			break
		}
	}
	var blocks []string
	for i, sh := range sheets {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if note, full := workbookFull(blocks, len(sheets)-i); full {
			blocks = append(blocks, note)
			break
		}
		if sh.offset < 0 || sh.offset >= len(data) {
			continue
		}
		md := "## " + sh.name
		if t := x.sheet(readBIFF(data[sh.offset:])); t != "" {
			md += "\n\n" + t
		}
		blocks = append(blocks, md)
	}
	return Result{Markdown: joinBlocks(blocks)}, nil
}

// readBIFF splits a stream into records, attaching CONTINUE records to the
// record they continue.
func readBIFF(b []byte) []biffRecord {
	var recs []biffRecord
	for off := 0; off+4 <= len(b); {
		typ := binary.LittleEndian.Uint16(b[off:])
		n := int(binary.LittleEndian.Uint16(b[off+2:]))
		off += 4
		if off+n > len(b) {
			n = len(b) - off
		}
		d := b[off : off+n]
		off += n
		if typ == recContinue && len(recs) > 0 {
			recs[len(recs)-1].conts = append(recs[len(recs)-1].conts, d)
			continue
		}
		recs = append(recs, biffRecord{typ: typ, data: d})
	}
	return recs
}

// sheet renders one worksheet's records, from its BOF to its EOF.
func (x *xls) sheet(recs []biffRecord) string {
	var g sheetGrid
	pendingFormula := [2]int{-1, -1}
	u16 := func(d []byte, i int) int { return int(binary.LittleEndian.Uint16(d[i:])) }
	for i, r := range recs {
		if i > 0 && r.typ == recEOF {
			break
		}
		d := r.data
		if len(d) < 6 && r.typ != recString {
			continue
		}
		switch r.typ {
		case recLabelSST:
			if len(d) >= 10 {
				if idx := int(binary.LittleEndian.Uint32(d[6:])); idx < len(x.strings) {
					g.set(u16(d, 0), u16(d, 2), x.strings[idx])
				}
			}
		case recLabel, recRString:
			s, _ := x.longString(d[6:])
			g.set(u16(d, 0), u16(d, 2), s)
		case recNumber:
			if len(d) >= 14 {
				g.set(u16(d, 0), u16(d, 2), x.number(math.Float64frombits(binary.LittleEndian.Uint64(d[6:])), u16(d, 4)))
			}
		case recRK:
			if len(d) >= 10 {
				g.set(u16(d, 0), u16(d, 2), x.number(rk(binary.LittleEndian.Uint32(d[6:])), u16(d, 4)))
			}
		case recMulRK:
			row, col := u16(d, 0), u16(d, 2)
			for p := 4; p+6 <= len(d)-2; p += 6 {
				g.set(row, col, x.number(rk(binary.LittleEndian.Uint32(d[p+2:])), u16(d, p)))
				col++
			}
		case recBoolErr:
			if len(d) >= 8 {
				v := d[6]
				if d[7] == 0 {
					g.set(u16(d, 0), u16(d, 2), map[bool]string{true: "TRUE", false: "FALSE"}[v != 0])
				} else {
					g.set(u16(d, 0), u16(d, 2), biffError(v))
				}
			}
		case recFormula:
			if len(d) < 14 {
				continue
			}
			row, col := u16(d, 0), u16(d, 2)
			res := d[6:14]
			if res[6] == 0xFF && res[7] == 0xFF {
				switch res[0] {
				case 0: // a string, in the STRING record that follows
					pendingFormula = [2]int{row, col}
				case 1:
					g.set(row, col, map[bool]string{true: "TRUE", false: "FALSE"}[res[2] != 0])
				case 2:
					g.set(row, col, biffError(res[2]))
				}
				continue
			}
			g.set(row, col, x.number(math.Float64frombits(binary.LittleEndian.Uint64(res)), u16(d, 4)))
		case recString:
			if pendingFormula[0] >= 0 {
				s, _ := x.longString(d)
				g.set(pendingFormula[0], pendingFormula[1], s)
				pendingFormula = [2]int{-1, -1}
			}
		}
	}
	return g.table()
}

// number shows a cell's number in its format: a date, a percentage, an
// amount, or else to 15 significant digits.
func (x *xls) number(f float64, xf int) string {
	if xf < 0 || xf >= len(x.xfFormats) {
		return number(f)
	}
	id := x.xfFormats[xf]
	nf, ok := x.formats[id]
	if !ok {
		nf = builtinNumFmt(id)
	}
	return nf.format(f, x.date1904)
}

// rk decodes an RK number: a 30-bit integer or the top of a double,
// perhaps divided by 100.
func rk(v uint32) float64 {
	var f float64
	if v&2 != 0 {
		f = float64(int32(v) >> 2)
	} else {
		f = math.Float64frombits(uint64(v&0xFFFFFFFC) << 32)
	}
	if v&1 != 0 {
		f /= 100
	}
	return f
}

func biffError(code byte) string {
	switch code {
	case 0x00:
		return "#NULL!"
	case 0x07:
		return "#DIV/0!"
	case 0x0F:
		return "#VALUE!"
	case 0x17:
		return "#REF!"
	case 0x1D:
		return "#NAME?"
	case 0x24:
		return "#NUM!"
	case 0x2A:
		return "#N/A"
	}
	return "#ERROR!"
}

// shortString reads a string with an 8-bit length (sheet names).
func (x *xls) shortString(d []byte) (string, int) {
	if len(d) < 1 {
		return "", 0
	}
	if x.biff5 {
		n := min(int(d[0]), len(d)-1)
		return decodeCodepage(d[1:1+n], x.codepageOr1252()), 1 + n
	}
	return x.chars(d[1:], int(d[0]))
}

// longString reads a string with a 16-bit length.
func (x *xls) longString(d []byte) (string, int) {
	if len(d) < 2 {
		return "", 0
	}
	n := int(binary.LittleEndian.Uint16(d))
	if x.biff5 {
		n = min(n, len(d)-2)
		return decodeCodepage(d[2:2+n], x.codepageOr1252()), 2 + n
	}
	s, used := x.chars(d[2:], n)
	return s, 2 + used
}

func (x *xls) codepageOr1252() int {
	if x.codepage == 0 || x.codepage == 1200 {
		return 1252
	}
	return x.codepage
}

// chars reads BIFF8 string characters after their length: an options byte
// (bit 0: two bytes per character), then the characters. Rich-text and
// phonetic data that may follow are skipped by the caller's count.
func (x *xls) chars(d []byte, n int) (string, int) {
	if len(d) < 1 {
		return "", 0
	}
	opts := d[0]
	p := 1
	if opts&0x08 != 0 {
		p += 2
	}
	if opts&0x04 != 0 {
		p += 4
	}
	wide := opts&1 != 0
	w := 1
	if wide {
		w = 2
	}
	n = min(n, max(0, (len(d)-p)/w))
	return decodeChars(d[p:p+n*w], wide), p + n*w
}

func decodeChars(b []byte, wide bool) string {
	if wide {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[2*i:])
		}
		return string(utf16.Decode(u))
	}
	r := make([]rune, len(b)) // compressed: the low bytes of UTF-16
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}

// sst reads the shared string table. Strings may break across CONTINUE
// records; where one does, its characters resume after a new options byte
// that says whether they are one byte or two.
func (x *xls) sst(r biffRecord) []string {
	parts := append([][]byte{r.data}, r.conts...)
	if len(parts[0]) < 8 {
		return nil
	}
	unique := int(binary.LittleEndian.Uint32(parts[0][4:]))
	part, pos := 0, 8
	// A string's header never straddles a CONTINUE; its characters may.
	need := func(n int) bool {
		if pos >= len(parts[part]) && part+1 < len(parts) {
			part, pos = part+1, 0
		}
		return pos+n <= len(parts[part])
	}
	out := make([]string, 0, min(unique, 1<<20))
	for len(out) < unique {
		if !need(3) {
			break
		}
		d := parts[part]
		n := int(binary.LittleEndian.Uint16(d[pos:]))
		opts := d[pos+2]
		pos += 3
		var runs, ext int
		if opts&0x08 != 0 {
			if !need(2) {
				break
			}
			runs = int(binary.LittleEndian.Uint16(parts[part][pos:]))
			pos += 2
		}
		if opts&0x04 != 0 {
			if !need(4) {
				break
			}
			ext = int(binary.LittleEndian.Uint32(parts[part][pos:]))
			pos += 4
		}
		wide := opts&1 != 0
		var s strings.Builder
		for n > 0 {
			if pos >= len(parts[part]) {
				if part+1 >= len(parts) || len(parts[part+1]) == 0 {
					n = 0
					break
				}
				part, pos = part+1, 0
				wide = parts[part][0]&1 != 0 // a continued string restates its width
				pos = 1
			}
			w := 1
			if wide {
				w = 2
			}
			take := min(n, (len(parts[part])-pos)/w)
			if take == 0 {
				pos = len(parts[part])
				continue
			}
			s.WriteString(decodeChars(parts[part][pos:pos+take*w], wide))
			pos += take * w
			n -= take
		}
		out = append(out, s.String())
		// Skip formatting runs and phonetic data, which may themselves
		// cross into the next CONTINUE record.
		skip := runs*4 + ext
		for skip > 0 {
			if pos >= len(parts[part]) {
				if part+1 >= len(parts) {
					break
				}
				part, pos = part+1, 0
			}
			k := min(skip, len(parts[part])-pos)
			pos += k
			skip -= k
		}
	}
	return out
}
