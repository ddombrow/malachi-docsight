package font

import (
	"bytes"
	"compress/zlib"
	"embed"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync"
	"unicode/utf8"
)

// cmapData holds Adobe's predefined CJK CMaps and CID-to-Unicode maps, as
// pdfminer.six ships them, converted by gen_cmaps.py.
//
//go:embed cmapdata/*.bin
var cmapData embed.FS

// tableCMap is a predefined CMap: codes of one to four bytes to CIDs,
// decoded as pdfminer walks its code trie.
type tableCMap struct {
	leaves   map[[2]uint32]int // (length, code) -> CID
	prefixes map[[2]uint32]bool
	vert     bool
}

func (c *tableCMap) vertical() bool { return c.vert }

// decode reads codes byte by byte. A byte that neither ends a code nor
// continues one is dropped, and decoding starts over at the next byte.
func (c *tableCMap) decode(b []byte) []int {
	var out []int
	var code, n uint32
	for _, x := range b {
		cand := code<<8 | uint32(x)
		if cid, ok := c.leaves[[2]uint32{n + 1, cand}]; ok {
			out = append(out, cid)
			code, n = 0, 0
		} else if c.prefixes[[2]uint32{n + 1, cand}] {
			code, n = cand, n+1
		} else {
			code, n = 0, 0
		}
	}
	return out
}

type predefined struct {
	cmap    *tableCMap
	unicode [2]toUnicode // horizontal, vertical
}

var (
	predefMu    sync.Mutex
	predefCache = map[string]*predefined{}
)

// loadPredefined reads an embedded table, or returns nil if there is none.
func loadPredefined(name string) *predefined {
	if name == "" || strings.ContainsAny(name, "/\\\x00") {
		return nil
	}
	predefMu.Lock()
	defer predefMu.Unlock()
	if p, ok := predefCache[name]; ok {
		return p
	}
	p, err := readPredefined(name)
	if err != nil {
		p = nil
	}
	predefCache[name] = p
	return p
}

func readPredefined(name string) (*predefined, error) {
	z, err := cmapData.ReadFile("cmapdata/" + name + ".bin")
	if err != nil {
		return nil, err
	}
	zr, err := zlib.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("DSCM1")) || len(data) < 10 {
		return nil, errors.New("bad cmap data")
	}
	p := &predefined{cmap: &tableCMap{leaves: map[[2]uint32]int{}, prefixes: map[[2]uint32]bool{}, vert: data[5]&1 != 0}}
	pos := 6
	next := func(n int) []byte {
		if pos+n > len(data) {
			panic("short cmap data") // embedded data, generated: cannot happen
		}
		b := data[pos : pos+n]
		pos += n
		return b
	}
	runs := binary.BigEndian.Uint32(next(4))
	for range runs {
		r := next(9)
		n := uint32(r[0])
		code := binary.BigEndian.Uint32(r[1:])
		count := uint32(binary.BigEndian.Uint16(r[5:]))
		cid := int(binary.BigEndian.Uint16(r[7:]))
		for i := range count {
			c := code + i
			p.cmap.leaves[[2]uint32{n, c}] = cid + int(i)
			for k := uint32(1); k < n; k++ {
				p.cmap.prefixes[[2]uint32{k, c >> (8 * (n - k))}] = true
			}
		}
	}
	for v := range 2 {
		m := toUnicode{}
		count := binary.BigEndian.Uint32(next(4))
		for range count {
			h := next(5)
			cid := int(binary.BigEndian.Uint16(h))
			n := int(binary.BigEndian.Uint16(h[2:]))
			s := string(next(int(h[4])))
			if n == 1 {
				m[cid] = s
				continue
			}
			r, _ := utf8.DecodeRuneInString(s)
			for i := range n {
				m[cid+i] = string(r + rune(i))
			}
		}
		p.unicode[v] = m
	}
	return p, nil
}
