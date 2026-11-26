// Package cfb reads Microsoft Compound File Binary files ([MS-CFB]), the
// "OLE2" container of legacy Office formats: .xls, .doc, .ppt and Outlook
// .msg. A compound file is a small file system: storages (directories)
// holding streams (files). This package reads it; it does not write.
//
// It reads untrusted files: chains that loop, sectors past the end, and
// sizes that do not fit are errors, never hangs or panics.
package cfb

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

var signature = []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}

// MaxStream bounds the size of one stream Read returns.
const MaxStream = 256 << 20

const (
	endOfChain = 0xFFFFFFFE
	freeSect   = 0xFFFFFFFF
	noStream   = 0xFFFFFFFF
)

// Is reports whether data starts like a compound file.
func Is(head []byte) bool { return bytes.HasPrefix(head, signature) }

// File is an opened compound file.
type File struct {
	r          io.ReaderAt
	size       int64
	sectorSize int64
	miniSize   int64
	miniCutoff uint64
	fat        []uint32
	miniFAT    []uint32
	miniStream []byte
	entries    []*Entry
}

// Entry is a storage or stream.
type Entry struct {
	Name     string
	IsStream bool
	Size     uint64
	start    uint32
	left     uint32
	right    uint32
	child    uint32
	f        *File
	children []*Entry
}

// Open reads a compound file's structure.
func Open(r io.ReaderAt, size int64) (*File, error) {
	hdr := make([]byte, 512)
	if _, err := r.ReadAt(hdr, 0); err != nil {
		return nil, fmt.Errorf("cfb: %w", err)
	}
	if !Is(hdr) {
		return nil, errors.New("cfb: not a compound file")
	}
	le := binary.LittleEndian
	shift := le.Uint16(hdr[0x1E:])
	miniShift := le.Uint16(hdr[0x20:])
	if shift != 9 && shift != 12 || miniShift != 6 {
		return nil, errors.New("cfb: unsupported sector size")
	}
	f := &File{
		r: r, size: size,
		sectorSize: 1 << shift,
		miniSize:   1 << miniShift,
		miniCutoff: uint64(le.Uint32(hdr[0x38:])),
	}
	nFAT := le.Uint32(hdr[0x2C:])
	dirStart := le.Uint32(hdr[0x30:])
	miniFATStart := le.Uint32(hdr[0x3C:])
	difatStart := le.Uint32(hdr[0x44:])
	nDIFAT := le.Uint32(hdr[0x48:])
	if int64(nFAT)*f.sectorSize > size+f.sectorSize {
		return nil, errors.New("cfb: FAT larger than the file")
	}

	// The FAT's sectors are listed by the DIFAT: 109 entries in the header,
	// then a chain of DIFAT sectors.
	var fatSectors []uint32
	for i := range 109 {
		if s := le.Uint32(hdr[0x4C+4*i:]); s < endOfChain {
			fatSectors = append(fatSectors, s)
		}
	}
	perSector := int(f.sectorSize/4) - 1
	seen := map[uint32]bool{}
	for s, n := difatStart, uint32(0); s < endOfChain && n < nDIFAT; n++ {
		if seen[s] {
			return nil, errors.New("cfb: DIFAT loops")
		}
		seen[s] = true
		b, err := f.sector(s)
		if err != nil {
			return nil, err
		}
		for i := range perSector {
			if v := le.Uint32(b[4*i:]); v < endOfChain {
				fatSectors = append(fatSectors, v)
			}
		}
		s = le.Uint32(b[4*perSector:])
	}
	if len(fatSectors) > int(nFAT) {
		fatSectors = fatSectors[:nFAT]
	}
	for _, s := range fatSectors {
		b, err := f.sector(s)
		if err != nil {
			return nil, err
		}
		for i := 0; i+4 <= len(b); i += 4 {
			f.fat = append(f.fat, le.Uint32(b[i:]))
		}
	}

	// Directory entries.
	dir, err := f.chain(dirStart, f.fat, f.sectorSize, f.readSector, MaxStream)
	if err != nil {
		return nil, fmt.Errorf("cfb: directory: %w", err)
	}
	for i := 0; i+128 <= len(dir); i += 128 {
		d := dir[i : i+128]
		// The name is UTF-16LE; its length in bytes counts the final NUL.
		nameLen := min(int(le.Uint16(d[64:])), 64)
		u := make([]uint16, 0, 32)
		for j := 0; j+1 < nameLen; j += 2 {
			u = append(u, le.Uint16(d[j:]))
		}
		for len(u) > 0 && u[len(u)-1] == 0 {
			u = u[:len(u)-1]
		}
		e := &Entry{
			Name:     string(utf16.Decode(u)),
			IsStream: d[66] == 2,
			left:     le.Uint32(d[68:]),
			right:    le.Uint32(d[72:]),
			child:    le.Uint32(d[76:]),
			start:    le.Uint32(d[116:]),
			Size:     le.Uint64(d[120:]),
			f:        f,
		}
		if f.sectorSize == 512 {
			e.Size &= 0xFFFFFFFF // version 3 files leave the high half undefined
		}
		if d[66] == 0 {
			e.Name = "" // unused entry
		}
		f.entries = append(f.entries, e)
	}
	if len(f.entries) == 0 {
		return nil, errors.New("cfb: no root entry")
	}

	// The mini stream (the root entry's data) holds streams smaller than
	// the cutoff, in 64-byte sectors listed by the mini FAT.
	root := f.entries[0]
	if mf, err := f.chain(miniFATStart, f.fat, f.sectorSize, f.readSector, MaxStream); err == nil {
		for i := 0; i+4 <= len(mf); i += 4 {
			f.miniFAT = append(f.miniFAT, le.Uint32(mf[i:]))
		}
	}
	if root.Size > 0 {
		if f.miniStream, err = f.chain(root.start, f.fat, f.sectorSize, f.readSector, int64(min(root.Size, MaxStream))); err != nil {
			return nil, fmt.Errorf("cfb: mini stream: %w", err)
		}
	}
	f.link(root, map[uint32]bool{0: true})
	return f, nil
}

// link builds each storage's child list from the red-black tree of its
// children, in tree order.
func (f *File) link(storage *Entry, seen map[uint32]bool) {
	var walk func(id uint32, depth int)
	walk = func(id uint32, depth int) {
		if id == noStream || int(id) >= len(f.entries) || seen[id] || depth > 64 {
			return
		}
		seen[id] = true
		e := f.entries[id]
		walk(e.left, depth+1)
		if e.Name != "" {
			storage.children = append(storage.children, e)
		}
		walk(e.right, depth+1)
		if !e.IsStream {
			f.link(e, seen)
		}
	}
	walk(storage.child, 0)
}

func (f *File) sector(s uint32) ([]byte, error) {
	off := (int64(s) + 1) * f.sectorSize // sector 0 follows the header
	if off >= f.size {
		return nil, fmt.Errorf("cfb: sector %d past the end", s)
	}
	// The last sector may be cut short; the rest reads as zeros.
	b := make([]byte, f.sectorSize)
	if n, err := f.r.ReadAt(b, off); err != nil && !(err == io.EOF && n > 0) {
		return nil, err
	}
	return b, nil
}

func (f *File) readSector(s uint32) ([]byte, error) { return f.sector(s) }

func (f *File) readMini(s uint32) ([]byte, error) {
	off := int64(s) * f.miniSize
	if off+f.miniSize > int64(len(f.miniStream)) {
		return nil, fmt.Errorf("cfb: mini sector %d past the end", s)
	}
	return f.miniStream[off : off+f.miniSize], nil
}

// chain reads the sectors of a chain, up to limit bytes.
func (f *File) chain(start uint32, table []uint32, size int64, read func(uint32) ([]byte, error), limit int64) ([]byte, error) {
	var out []byte
	seen := map[uint32]bool{}
	for s := start; s < endOfChain; {
		if seen[s] {
			return nil, errors.New("sector chain loops")
		}
		seen[s] = true
		b, err := read(s)
		if err != nil {
			return nil, err
		}
		out = append(out, b...)
		if int64(len(out)) >= limit {
			return out[:limit], nil
		}
		if int(s) >= len(table) {
			return nil, errors.New("sector chain runs past the allocation table")
		}
		s = table[s]
	}
	return out, nil
}

// Root returns the root storage.
func (f *File) Root() *Entry { return f.entries[0] }

// Children lists a storage's entries.
func (e *Entry) Children() []*Entry { return e.children }

// Child returns the named child, or nil. Names compare without regard to
// case, as [MS-CFB] 2.6.4 has them compared.
func (e *Entry) Child(name string) *Entry {
	for _, c := range e.children {
		if strings.EqualFold(c.Name, name) {
			return c
		}
	}
	return nil
}

// Read returns a stream's data.
func (e *Entry) Read() ([]byte, error) {
	if !e.IsStream {
		return nil, fmt.Errorf("cfb: %s is a storage", e.Name)
	}
	if e.Size > MaxStream {
		return nil, fmt.Errorf("cfb: stream %s larger than %d MB", e.Name, MaxStream>>20)
	}
	if e.Size == 0 {
		return nil, nil
	}
	f := e.f
	if e.Size < f.miniCutoff {
		return f.chain(e.start, f.miniFAT, f.miniSize, f.readMini, int64(e.Size))
	}
	return f.chain(e.start, f.fat, f.sectorSize, f.readSector, int64(e.Size))
}
