// Package pdf reads the object structure of PDF files: objects, cross
// reference tables and streams, object streams, stream filters, encryption,
// and the page tree. It is the syntax layer under text extraction, after
// pdfminer.six's psparser, pdfparser, pdfdocument, pdftypes and pdfpage.
//
// It is built for reading files from anywhere: it repairs what it can (a
// broken cross reference table, a wrong stream length, a truncated zlib
// stream), bounds what it allocates, and reports what it cannot read as an
// error rather than a panic.
package pdf

import (
	"fmt"
	"strconv"
	"strings"
)

// Object is a PDF object: nil (null), bool, int, float64, String, Name,
// Array, Dict, *Stream, Ref, or, in content streams only, Keyword.
type Object any

// Name is a PDF name, without its slash and with #xx escapes decoded.
type Name string

// String is a PDF string's bytes, already decrypted.
type String string

// Keyword is a bare word in a content stream, such as an operator.
type Keyword string

// Ref is an indirect reference to object Num, generation Gen.
type Ref struct{ Num, Gen int }

// Array is a PDF array.
type Array []Object

// Dict is a PDF dictionary.
type Dict map[Name]Object

// Stream is a stream object: its dictionary and its still-encoded data.
type Stream struct {
	Dict Dict
	raw  []byte // as stored in the file, possibly encrypted
	ref  Ref    // the indirect object it is, for decryption; zero if none
	doc  *Document
}

func (r Ref) String() string { return fmt.Sprintf("%d %d R", r.Num, r.Gen) }

// Format renders an object compactly, for errors and debugging.
func Format(o Object) string {
	var b strings.Builder
	format(&b, o, 0)
	return b.String()
}

func format(b *strings.Builder, o Object, depth int) {
	if depth > 8 {
		b.WriteString("…")
		return
	}
	switch v := o.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case int:
		b.WriteString(strconv.Itoa(v))
	case float64:
		b.WriteString(strconv.FormatFloat(v, 'g', -1, 64))
	case String:
		b.WriteString(strconv.Quote(string(v)))
	case Name:
		b.WriteString("/" + string(v))
	case Keyword:
		b.WriteString(string(v))
	case Ref:
		b.WriteString(v.String())
	case Array:
		b.WriteString("[")
		for i, e := range v {
			if i > 0 {
				b.WriteString(" ")
			}
			format(b, e, depth+1)
		}
		b.WriteString("]")
	case Dict:
		b.WriteString("<<")
		for k, e := range v {
			b.WriteString(" /" + string(k) + " ")
			format(b, e, depth+1)
		}
		b.WriteString(" >>")
	case *Stream:
		format(b, v.Dict, depth)
		b.WriteString(" stream")
	default:
		fmt.Fprintf(b, "%v", v)
	}
}

// Num reads a number, integer or real.
func Num(o Object) (float64, bool) {
	switch v := o.(type) {
	case int:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

// Int reads an integer, truncating a real.
func Int(o Object) (int, bool) {
	switch v := o.(type) {
	case int:
		return v, true
	case float64:
		if v > -1<<53 && v < 1<<53 {
			return int(v), true
		}
	}
	return 0, false
}
