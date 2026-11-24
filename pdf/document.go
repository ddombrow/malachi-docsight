package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
)

// MaxFile bounds the size of a PDF Open reads into memory.
const MaxFile = 512 << 20

// Document is an opened PDF.
type Document struct {
	data    []byte
	xref    map[int]xrefEntry
	trailer Dict
	crypt   *security

	cache     map[Ref]Object
	objStms   map[int]*objStm
	resolving map[Ref]bool
	scanned   bool // the fallback scan has run
	// Repaired says the cross reference data was unreadable and objects were
	// found by scanning the file instead.
	Repaired bool
}

type xrefEntry struct {
	offset int // byte offset, for an object stored in the file
	gen    int
	stm    int // object stream number, for a compressed object
	index  int // index within that stream
	inStm  bool
}

// ErrPassword is returned when an encrypted document opens with neither the
// empty password nor the one given.
var ErrPassword = errors.New("pdf: incorrect password")

// Open reads a PDF. Password is tried as the user and then the owner
// password; most encrypted files open with the empty one.
func Open(r io.ReaderAt, size int64, password string) (*Document, error) {
	if size > MaxFile {
		return nil, fmt.Errorf("pdf: file larger than %d MB", MaxFile>>20)
	}
	data := make([]byte, size)
	if _, err := r.ReadAt(data, 0); err != nil && err != io.EOF {
		return nil, err
	}
	return OpenBytes(data, password)
}

// OpenBytes reads a PDF held in memory. The document keeps data.
func OpenBytes(data []byte, password string) (*Document, error) {
	d := &Document{
		data:      data,
		xref:      map[int]xrefEntry{},
		cache:     map[Ref]Object{},
		objStms:   map[int]*objStm{},
		resolving: map[Ref]bool{},
	}
	if err := d.loadXref(); err != nil {
		d.xref = map[int]xrefEntry{}
		d.trailer = nil
		d.scanObjects()
		d.findTrailer()
	}
	if d.trailer["Encrypt"] != nil {
		if err := d.initSecurity(password); err != nil {
			return nil, err
		}
		// Anything read so far was read without the key.
		d.cache = map[Ref]Object{}
		d.objStms = map[int]*objStm{}
	}
	if d.scanned {
		d.scanObjStms()
	}
	if d.catalog() == nil && !d.scanned {
		d.scan()
	}
	if d.catalog() == nil {
		return nil, errors.New("pdf: no document catalog found; not a PDF, or damaged beyond repair")
	}
	return d, nil
}

// Trailer returns the trailer dictionary.
func (d *Document) Trailer() Dict { return d.trailer }

func (d *Document) catalog() Dict {
	c, _ := d.Resolve(d.trailer["Root"]).(Dict)
	if c == nil {
		return nil
	}
	return c
}

// Resolve follows references until it reaches a direct object. A missing
// or unreadable object resolves to nil, as PDF readers must treat it.
func (d *Document) Resolve(o Object) Object {
	for range 32 {
		r, ok := o.(Ref)
		if !ok {
			return o
		}
		o = d.object(r)
	}
	return nil
}

// Dict resolves o and returns it as a dictionary, or nil. A stream yields
// its dictionary.
func (d *Document) Dict(o Object) Dict {
	switch v := d.Resolve(o).(type) {
	case Dict:
		return v
	case *Stream:
		return v.Dict
	}
	return nil
}

// Array resolves o and returns it as an array, or nil.
func (d *Document) Array(o Object) Array {
	a, _ := d.Resolve(o).(Array)
	return a
}

// Name resolves o and returns it as a name, or "".
func (d *Document) Name(o Object) Name {
	n, _ := d.Resolve(o).(Name)
	return n
}

// Num resolves o and returns it as a number.
func (d *Document) Num(o Object) (float64, bool) { return Num(d.Resolve(o)) }

// Int resolves o and returns it as an integer.
func (d *Document) Int(o Object) (int, bool) { return Int(d.Resolve(o)) }

// Stream resolves o and returns it as a stream, or nil.
func (d *Document) Stream(o Object) *Stream {
	s, _ := d.Resolve(o).(*Stream)
	return s
}

func (d *Document) object(r Ref) Object {
	if o, ok := d.cache[r]; ok {
		return o
	}
	if d.resolving[r] {
		return nil // a reference cycle, such as a stream whose Length is itself
	}
	d.resolving[r] = true
	defer delete(d.resolving, r)
	o, ok := d.load(r)
	if !ok && !d.scanned {
		// The cross reference data was wrong about this object; find it
		// by scanning, keeping what the tables said about the rest.
		d.scan()
		o, _ = d.load(r)
	}
	d.cache[r] = o
	return o
}

func (d *Document) load(r Ref) (Object, bool) {
	e, ok := d.xref[r.Num]
	if !ok {
		return nil, false
	}
	if e.inStm {
		return d.fromObjStm(e.stm, e.index, r.Num)
	}
	num, o, err := d.indirectAt(e.offset)
	if err != nil || num != r.Num {
		return nil, false
	}
	if d.crypt != nil {
		if s, ok := o.(*Stream); !ok || s.Dict["Type"] != Name("XRef") {
			o = d.crypt.decryptObject(o, r)
		}
	}
	return o, true
}

// indirectAt parses "num gen obj ... endobj" at offset.
func (d *Document) indirectAt(offset int) (int, Object, error) {
	if offset < 0 || offset >= len(d.data) {
		return 0, nil, errors.New("offset out of range")
	}
	p := &parser{b: d.data, pos: offset}
	p.skipSpace()
	num, err1 := strconv.Atoi(string(p.word()))
	p.skipSpace()
	gen, err2 := strconv.Atoi(string(p.word()))
	p.skipSpace()
	if err1 != nil || err2 != nil || string(p.word()) != "obj" {
		return 0, nil, fmt.Errorf("no object at offset %d", offset)
	}
	o, err := p.object(0)
	if err != nil && err != errEOF {
		return 0, nil, err
	}
	if dict, ok := o.(Dict); ok {
		save := p.pos
		p.skipSpace()
		if bytes.HasPrefix(p.b[p.pos:], []byte("stream")) {
			p.pos += len("stream")
			return num, d.stream(p, dict, Ref{num, gen}), nil
		}
		p.pos = save
	}
	return num, o, nil
}

// stream reads a stream's data after the "stream" keyword. A wrong Length,
// which real files have, is repaired by finding "endstream".
func (d *Document) stream(p *parser, dict Dict, ref Ref) *Stream {
	if p.pos < len(p.b) && p.b[p.pos] == '\r' {
		p.pos++
	}
	if p.pos < len(p.b) && p.b[p.pos] == '\n' {
		p.pos++
	}
	start := p.pos
	length := -1
	if n, ok := d.Int(dict["Length"]); ok && n >= 0 && start+n <= len(p.b) {
		end := start + n
		rest := bytes.TrimLeft(p.b[end:min(end+32, len(p.b))], "\x00\t\n\f\r ")
		if bytes.HasPrefix(rest, []byte("endstream")) {
			length = n
		}
	}
	if length < 0 {
		i := bytes.Index(p.b[start:], []byte("endstream"))
		if i < 0 {
			i = len(p.b) - start
		}
		raw := p.b[start : start+i]
		// The data ends before the end-of-line that precedes endstream.
		if bytes.HasSuffix(raw, []byte("\r\n")) {
			raw = raw[:len(raw)-2]
		} else if bytes.HasSuffix(raw, []byte("\n")) || bytes.HasSuffix(raw, []byte("\r")) {
			raw = raw[:len(raw)-1]
		}
		length = len(raw)
	}
	return &Stream{Dict: dict, raw: p.b[start : start+length], ref: ref, doc: d}
}

// loadXref reads the cross reference sections, newest first, following
// /Prev back through incremental updates.
func (d *Document) loadXref() error {
	i := bytes.LastIndex(d.data, []byte("startxref"))
	if i < 0 {
		return errors.New("no startxref")
	}
	p := &parser{b: d.data, pos: i + len("startxref")}
	p.skipSpace()
	offset, err := strconv.Atoi(string(p.word()))
	if err != nil {
		return errors.New("bad startxref")
	}
	seen := map[int]bool{}
	for offset >= 0 && !seen[offset] && len(seen) < 1024 {
		seen[offset] = true
		trailer, err := d.xrefSection(offset)
		if err != nil {
			return err
		}
		if d.trailer == nil {
			d.trailer = Dict{}
		}
		for k, v := range trailer {
			if _, ok := d.trailer[k]; !ok && k != "Prev" && k != "XRefStm" {
				d.trailer[k] = v
			}
		}
		// A hybrid file lists its compressed objects in a separate stream.
		if stm, ok := Int(trailer["XRefStm"]); ok && !seen[stm] {
			seen[stm] = true
			if _, err := d.xrefSection(stm); err != nil {
				return err
			}
		}
		next, ok := Int(trailer["Prev"])
		if !ok {
			break
		}
		offset = next
	}
	if d.trailer["Root"] == nil {
		return errors.New("no Root in trailer")
	}
	return nil
}

// xrefSection reads a table or stream at offset, adding the entries that
// newer sections have not already given.
func (d *Document) xrefSection(offset int) (Dict, error) {
	if offset >= len(d.data) {
		return nil, errors.New("xref offset out of range")
	}
	p := &parser{b: d.data, pos: offset}
	p.skipSpace()
	if bytes.HasPrefix(d.data[p.pos:], []byte("xref")) {
		p.pos += 4
		return d.xrefTable(p)
	}
	_, o, err := d.indirectAt(offset)
	if err != nil {
		return nil, err
	}
	s, ok := o.(*Stream)
	if !ok || s.Dict["Type"] != Name("XRef") {
		return nil, errors.New("no xref at offset")
	}
	return s.Dict, d.xrefStream(s)
}

func (d *Document) xrefTable(p *parser) (Dict, error) {
	for {
		p.skipSpace()
		w := p.word()
		if string(w) == "trailer" {
			o, err := p.object(0)
			t, ok := o.(Dict)
			if err != nil || !ok {
				return nil, errors.New("bad trailer")
			}
			return t, nil
		}
		start, err1 := strconv.Atoi(string(w))
		p.skipSpace()
		count, err2 := strconv.Atoi(string(p.word()))
		if err1 != nil || err2 != nil || count < 0 || count > 1<<24 {
			return nil, errors.New("bad xref subsection")
		}
		for i := range count {
			p.skipSpace()
			off, err1 := strconv.Atoi(string(p.word()))
			p.skipSpace()
			gen, err2 := strconv.Atoi(string(p.word()))
			p.skipSpace()
			kind := string(p.word())
			if err1 != nil || err2 != nil || (kind != "n" && kind != "f") {
				return nil, errors.New("bad xref entry")
			}
			num := start + i
			if _, ok := d.xref[num]; !ok && kind == "n" && off > 0 {
				d.xref[num] = xrefEntry{offset: off, gen: gen}
			}
		}
	}
}

func (d *Document) xrefStream(s *Stream) error {
	data, err := s.Decode()
	if err != nil {
		return err
	}
	var w [3]int
	wa := d.Array(s.Dict["W"])
	if len(wa) < 3 {
		return errors.New("xref stream without W")
	}
	for i := range 3 {
		w[i], _ = d.Int(wa[i])
		if w[i] < 0 || w[i] > 8 {
			return errors.New("bad xref stream W")
		}
	}
	index := d.Array(s.Dict["Index"])
	if index == nil {
		size, _ := d.Int(s.Dict["Size"])
		index = Array{0, size}
	}
	row := w[0] + w[1] + w[2]
	if row == 0 {
		return errors.New("bad xref stream W")
	}
	field := func(b []byte, def int) int {
		if len(b) == 0 {
			return def
		}
		v := 0
		for _, c := range b {
			v = v<<8 | int(c)
		}
		return v
	}
	pos := 0
	for i := 0; i+1 < len(index); i += 2 {
		start, _ := Int(index[i])
		count, _ := Int(index[i+1])
		for j := 0; j < count && pos+row <= len(data); j++ {
			r := data[pos : pos+row]
			pos += row
			typ := field(r[:w[0]], 1)
			a := field(r[w[0]:w[0]+w[1]], 0)
			b := field(r[w[0]+w[1]:], 0)
			num := start + j
			if _, ok := d.xref[num]; ok {
				continue
			}
			switch typ {
			case 1:
				d.xref[num] = xrefEntry{offset: a, gen: b}
			case 2:
				d.xref[num] = xrefEntry{inStm: true, stm: a, index: b}
			}
		}
	}
	return nil
}

var objCue = regexp.MustCompile(`(\d+)[\x00\t\n\f\r ]+(\d+)[\x00\t\n\f\r ]+obj\b`)

// scan rebuilds the cross reference data by finding every "n g obj" in the
// file, later definitions winning, as pdfminer's fallback does. Entries
// the tables gave for objects the scan does not find are kept.
func (d *Document) scan() {
	d.scanObjects()
	d.scanObjStms()
	if d.catalog() == nil {
		d.findTrailer()
	}
}

func (d *Document) scanObjects() {
	d.scanned = true
	d.Repaired = true
	for _, m := range objCue.FindAllSubmatchIndex(d.data, -1) {
		if m[0] > 0 && isRegular(d.data[m[0]-1]) {
			continue // digits that are the tail of something else
		}
		num, err1 := strconv.Atoi(string(d.data[m[2]:m[3]]))
		gen, err2 := strconv.Atoi(string(d.data[m[4]:m[5]]))
		if err1 != nil || err2 != nil {
			continue
		}
		d.xref[num] = xrefEntry{offset: m[0], gen: gen}
		delete(d.cache, Ref{num, gen})
	}
}

// scanObjStms registers the objects inside every object stream found.
func (d *Document) scanObjStms() {
	for num, e := range d.xref {
		if e.inStm || !bytes.Contains(d.data[e.offset:min(e.offset+512, len(d.data))], []byte("/ObjStm")) {
			continue
		}
		s := d.Stream(Ref{num, e.gen})
		if s == nil || s.Dict["Type"] != Name("ObjStm") {
			continue
		}
		stm, err := d.parseObjStm(s)
		if err != nil {
			continue
		}
		d.objStms[num] = stm
		for i, n := range stm.nums {
			if _, ok := d.xref[n]; !ok {
				d.xref[n] = xrefEntry{inStm: true, stm: num, index: i}
			}
		}
	}
}

// findTrailer finds a trailer for a damaged file: the last "trailer"
// dictionary naming a catalog, else the newest xref stream's dictionary,
// else one made around the catalog object itself.
func (d *Document) findTrailer() {
	d.trailer = nil
	for i := bytes.LastIndex(d.data, []byte("trailer")); i >= 0 && d.trailer == nil; {
		p := &parser{b: d.data, pos: i + len("trailer")}
		if t, ok := mustObject(p).(Dict); ok && t["Root"] != nil {
			d.trailer = t
		}
		i = bytes.LastIndex(d.data[:i], []byte("trailer"))
	}
	if d.trailer != nil && d.catalog() != nil {
		return
	}
	best := -1
	for num, e := range d.xref {
		if e.inStm || e.offset < best {
			continue
		}
		if s, ok := d.Resolve(Ref{num, e.gen}).(*Stream); ok && s.Dict["Type"] == Name("XRef") && s.Dict["Root"] != nil {
			d.trailer, best = s.Dict, e.offset
		}
	}
	if d.trailer != nil && d.catalog() != nil {
		return
	}
	for num, e := range d.xref {
		if dict, ok := d.Resolve(Ref{num, e.gen}).(Dict); ok && dict["Type"] == Name("Catalog") {
			d.trailer = Dict{"Root": Ref{num, e.gen}}
			return
		}
	}
	if d.trailer == nil {
		d.trailer = Dict{}
	}
}

func mustObject(p *parser) Object {
	o, _ := p.object(0)
	return o
}

// objStm is a parsed object stream.
type objStm struct {
	nums []int
	objs []Object
}

func (d *Document) fromObjStm(stmNum, index, num int) (Object, bool) {
	stm, ok := d.objStms[stmNum]
	if !ok {
		s := d.Stream(Ref{stmNum, 0})
		if s == nil || s.Dict["Type"] != Name("ObjStm") {
			return nil, false
		}
		var err error
		if stm, err = d.parseObjStm(s); err != nil {
			return nil, false
		}
		d.objStms[stmNum] = stm
	}
	if index < len(stm.nums) && stm.nums[index] == num {
		return stm.objs[index], true
	}
	for i, n := range stm.nums { // a wrong index: look the number up
		if n == num {
			return stm.objs[i], true
		}
	}
	return nil, false
}

func (d *Document) parseObjStm(s *Stream) (*objStm, error) {
	data, err := s.Decode()
	if err != nil {
		return nil, err
	}
	n, _ := d.Int(s.Dict["N"])
	first, _ := d.Int(s.Dict["First"])
	if n < 0 || n > 1<<20 || first < 0 || first > len(data) {
		return nil, errors.New("bad object stream")
	}
	p := &parser{b: data}
	stm := &objStm{}
	var offsets []int
	for range n {
		num, ok1 := Int(mustObject(p))
		off, ok2 := Int(mustObject(p))
		if !ok1 || !ok2 {
			break
		}
		stm.nums = append(stm.nums, num)
		offsets = append(offsets, off)
	}
	for _, off := range offsets {
		p := &parser{b: data, pos: first + off}
		if p.pos > len(data) {
			p.pos = len(data)
		}
		stm.objs = append(stm.objs, mustObject(p))
	}
	return stm, nil
}
