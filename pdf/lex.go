package pdf

import (
	"bytes"
	"errors"
	"strconv"
)

// errEOF ends parsing at the end of the data.
var errEOF = errors.New("unexpected end of data")

// maxDepth bounds how deeply arrays and dictionaries may nest, so a crafted
// file cannot exhaust the stack.
const maxDepth = 256

func isSpace(c byte) bool {
	switch c {
	case 0, '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func isRegular(c byte) bool { return !isSpace(c) && !isDelim(c) }

// parser reads objects from PDF syntax in b, starting at pos.
type parser struct {
	b   []byte
	pos int
	// content parses a content stream: bare words are returned as
	// Keywords, and "n g R" is not a reference.
	content bool
}

// skipSpace skips whitespace and comments.
func (p *parser) skipSpace() {
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		if isSpace(c) {
			p.pos++
			continue
		}
		if c == '%' {
			for p.pos < len(p.b) && p.b[p.pos] != '\r' && p.b[p.pos] != '\n' {
				p.pos++
			}
			continue
		}
		return
	}
}

// word reads a run of regular characters.
func (p *parser) word() []byte {
	start := p.pos
	for p.pos < len(p.b) && isRegular(p.b[p.pos]) {
		p.pos++
	}
	return p.b[start:p.pos]
}

// object reads the next object. At the end of an array or dictionary it
// returns the closing delimiter as a Keyword ("]" or ">>").
func (p *parser) object(depth int) (Object, error) {
	if depth > maxDepth {
		return nil, errors.New("objects nested too deeply")
	}
	p.skipSpace()
	if p.pos >= len(p.b) {
		return nil, errEOF
	}
	c := p.b[p.pos]
	switch {
	case c == '/':
		p.pos++
		return p.name(), nil
	case c == '(':
		p.pos++
		return p.literalString(), nil
	case c == '<':
		if p.pos+1 < len(p.b) && p.b[p.pos+1] == '<' {
			p.pos += 2
			return p.dict(depth)
		}
		p.pos++
		return p.hexString(), nil
	case c == '>':
		if p.pos+1 < len(p.b) && p.b[p.pos+1] == '>' {
			p.pos += 2
			return Keyword(">>"), nil
		}
		p.pos++
		return Keyword(">"), nil
	case c == '[':
		p.pos++
		return p.array(depth)
	case c == ']':
		p.pos++
		return Keyword("]"), nil
	case c == '{' || c == '}' || c == ')':
		p.pos++
		return Keyword(string(c)), nil
	case c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9'):
		return p.number(), nil
	}
	w := p.word()
	switch string(w) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null":
		return nil, nil
	}
	return Keyword(w), nil
}

// number reads a number, and in file syntax an "n g R" reference. Malformed
// numbers (such as "--1" or "1.2.3", which real files contain) read as
// what parses of them, or 0.
func (p *parser) number() Object {
	w := p.word()
	if i, err := strconv.Atoi(string(w)); err == nil {
		if !p.content && i >= 0 {
			if ref, ok := p.ref(i); ok {
				return ref
			}
		}
		return i
	}
	if f, err := strconv.ParseFloat(string(w), 64); err == nil {
		return f
	}
	// Tolerate doubled signs and stray characters.
	s := bytes.TrimLeft(w, "+-")
	neg := bytes.Count(w[:len(w)-len(s)], []byte("-"))%2 == 1
	end := 0
	dot := false
	for end < len(s) && (s[end] >= '0' && s[end] <= '9' || s[end] == '.' && !dot) {
		dot = dot || s[end] == '.'
		end++
	}
	f, _ := strconv.ParseFloat(string(s[:end]), 64)
	if neg {
		f = -f
	}
	if f == float64(int(f)) && !dot {
		return int(f)
	}
	return f
}

// ref reads " g R" after an object number, restoring the position if it is
// not there.
func (p *parser) ref(num int) (Ref, bool) {
	save := p.pos
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.b) && p.b[p.pos] >= '0' && p.b[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == start || p.pos >= len(p.b) || !isSpace(p.b[p.pos]) {
		p.pos = save
		return Ref{}, false
	}
	gen, _ := strconv.Atoi(string(p.b[start:p.pos]))
	p.skipSpace()
	if p.pos < len(p.b) && p.b[p.pos] == 'R' && (p.pos+1 == len(p.b) || !isRegular(p.b[p.pos+1])) {
		p.pos++
		return Ref{num, gen}, true
	}
	p.pos = save
	return Ref{}, false
}

func (p *parser) name() Name {
	w := p.word()
	if bytes.IndexByte(w, '#') < 0 {
		return Name(w)
	}
	out := make([]byte, 0, len(w))
	for i := 0; i < len(w); i++ {
		if w[i] == '#' && i+2 < len(w) {
			if v, err := strconv.ParseUint(string(w[i+1:i+3]), 16, 8); err == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, w[i])
	}
	return Name(out)
}

func (p *parser) literalString() String {
	var out []byte
	depth := 1
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		p.pos++
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return String(out)
			}
		case '\\':
			if p.pos >= len(p.b) {
				return String(out)
			}
			e := p.b[p.pos]
			p.pos++
			switch e {
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case '\r':
				if p.pos < len(p.b) && p.b[p.pos] == '\n' {
					p.pos++
				}
				continue
			case '\n':
				continue
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					for range 2 {
						if p.pos < len(p.b) && p.b[p.pos] >= '0' && p.b[p.pos] <= '7' {
							v = v*8 + int(p.b[p.pos]-'0')
							p.pos++
						}
					}
					c = byte(v)
				} else {
					c = e // \( \) \\ and unknown escapes
				}
			}
		}
		out = append(out, c)
	}
	return String(out)
}

func (p *parser) hexString() String {
	var out []byte
	var hi byte
	half := false
	for p.pos < len(p.b) {
		c := p.b[p.pos]
		p.pos++
		if c == '>' {
			break
		}
		var v byte
		switch {
		case c >= '0' && c <= '9':
			v = c - '0'
		case c >= 'a' && c <= 'f':
			v = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			v = c - 'A' + 10
		default:
			continue
		}
		if half {
			out = append(out, hi<<4|v)
		} else {
			hi = v
		}
		half = !half
	}
	if half {
		out = append(out, hi<<4)
	}
	return String(out)
}

func (p *parser) array(depth int) (Object, error) {
	var a Array
	for {
		o, err := p.object(depth + 1)
		if err != nil {
			return a, err
		}
		if k, ok := o.(Keyword); ok {
			if k == "]" {
				return a, nil
			}
			if !p.content && (k == ">>" || k == "endobj" || k == "stream") {
				// A missing ]: give back what ends the enclosing object.
				p.pos -= len(k)
				return a, nil
			}
		}
		a = append(a, o)
	}
}

func (p *parser) dict(depth int) (Object, error) {
	d := Dict{}
	for {
		k, err := p.object(depth + 1)
		if err != nil {
			return d, err
		}
		if kw, ok := k.(Keyword); ok {
			if kw == ">>" {
				return d, nil
			}
			if kw == "endobj" || kw == "stream" {
				p.pos -= len(kw)
				return d, nil
			}
		}
		key, ok := k.(Name)
		if !ok {
			continue // junk where a key belongs
		}
		v, err := p.object(depth + 1)
		if err != nil {
			return d, err
		}
		if kw, ok := v.(Keyword); ok && (kw == ">>" || kw == "endobj") && !p.content {
			p.pos -= len(kw) // a key with no value
			continue
		}
		if v != nil { // a null value is the same as no entry
			d[key] = v
		}
	}
}
