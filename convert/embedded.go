package convert

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// Office documents embed others as OLE objects: a chart's data sheet, a
// pasted worksheet, a document inside a document, a packaged file. Each is
// a compound-file storage; docsight converts the ones it can read, in
// place, under a heading naming what they are.

// embeddedObject converts an embedded object's storage. It returns the
// object's kind ("Excel workbook") and its Markdown, or "" when the object
// holds nothing docsight reads, such as an equation or a picture.
func embeddedObject(ctx context.Context, st *cfb.Entry) (string, string) {
	depth, _ := ctx.Value(nestingKey{}).(int)
	if depth >= maxNesting || st == nil || st.IsStream {
		return "", ""
	}
	ctx = context.WithValue(ctx, nestingKey{}, depth+1)
	var res Result
	var err error
	kind := ""
	switch {
	case st.Child("WordDocument") != nil:
		kind = "Word document"
		res, err = docFromStorage(ctx, st)
	case st.Child("Workbook") != nil || st.Child("Book") != nil:
		kind = "Excel workbook"
		res, err = xlsFromStorage(ctx, st)
	case st.Child("PowerPoint Document") != nil:
		kind = "PowerPoint presentation"
		res, err = pptFromStorage(ctx, st)
	case st.Child("Package") != nil:
		// An OOXML document (.docx, .xlsx, .pptx) wrapped for embedding.
		data, rerr := st.Child("Package").Read()
		if rerr != nil {
			return "", ""
		}
		res, err = Convert(ctx, Input{Reader: bytes.NewReader(data), Size: int64(len(data))})
		kind = embeddedKind(res.MIME)
	case st.Child("\x01Ole10Native") != nil:
		// A packaged file: its name, then its bytes.
		data, rerr := st.Child("\x01Ole10Native").Read()
		if rerr != nil {
			return "", ""
		}
		label, payload := ole10Native(data)
		// The label is a file name in the system's ANSI code page; drop it
		// if it is not printable, as in a damaged or unusual package.
		name := decodeCodepage([]byte(label), 1252)
		if strings.IndexFunc(name, func(r rune) bool { return r < 0x20 }) >= 0 {
			name = ""
		}
		res, err = Convert(ctx, Input{Name: name, Reader: bytes.NewReader(payload), Size: int64(len(payload))})
		kind = "file"
		if name != "" {
			kind = "file " + path.Base(strings.ReplaceAll(name, `\`, "/"))
		}
	case st.Child("CONTENTS") != nil:
		// Some applications (Acrobat) store their file in a CONTENTS stream.
		data, rerr := st.Child("CONTENTS").Read()
		if rerr != nil {
			return "", ""
		}
		res, err = Convert(ctx, Input{Reader: bytes.NewReader(data), Size: int64(len(data))})
		kind = embeddedKind(res.MIME)
	default:
		return "", ""
	}
	if err != nil || strings.TrimSpace(res.Markdown) == "" {
		return "", ""
	}
	// A picture or sound in a document says nothing as metadata.
	for _, media := range []string{"image/", "audio/", "video/"} {
		if strings.HasPrefix(res.MIME, media) {
			return "", ""
		}
	}
	return kind, strings.TrimSpace(res.Markdown)
}

// embeddedBytes converts an embedded object stored as the bytes of a whole
// compound file, as PowerPoint stores them.
func embeddedBytes(ctx context.Context, data []byte) (string, string) {
	f, err := cfb.Open(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ""
	}
	return embeddedObject(ctx, f.Root())
}

func embeddedKind(mime string) string {
	switch mime {
	case mimeDOCX, mimeDOC:
		return "Word document"
	case mimeXLSX, mimeXLS:
		return "Excel workbook"
	case mimePPTX, mimePPT:
		return "PowerPoint presentation"
	case mimePDF:
		return "PDF"
	case "":
		return "object"
	}
	return "document (" + mime + ")"
}

// embeddedBlock renders a converted object under a heading.
func embeddedBlock(kind, md string) string {
	return "**Embedded " + kind + ":**\n\n" + md
}

// ole10Native unpacks an OLE 1.0 packaged file: a size, a flag, the label
// and source path as NUL-terminated strings, two more fields, the temporary
// path, then the data and its size. It returns the label and the data; if
// the layout is not as expected, all but the size prefix.
func ole10Native(b []byte) (string, []byte) {
	if len(b) < 6 {
		return "", nil
	}
	whole := b[4:]
	p := 6
	cstr := func() (string, bool) {
		i := bytes.IndexByte(b[p:], 0)
		if i < 0 {
			return "", false
		}
		s := string(b[p : p+i])
		p += i + 1
		return s, true
	}
	label, ok1 := cstr()
	_, ok2 := cstr() // the source path
	if !ok1 || !ok2 || p+8 > len(b) {
		return "", whole
	}
	p += 4 // flags and an unknown field
	n := int(binary.LittleEndian.Uint32(b[p:]))
	p += 4
	if n < 0 || p+n+4 > len(b) {
		return label, whole
	}
	p += n // the temporary path
	size := int(binary.LittleEndian.Uint32(b[p:]))
	p += 4
	if size < 0 || p+size > len(b) {
		return label, whole
	}
	return label, b[p : p+size]
}

var errNoObject = errors.New("no embedded object")

// inflateZlib decompresses an embedded object, no larger than the size it
// declares (bounded by maxPart).
func inflateZlib(data []byte, size int) ([]byte, error) {
	if size < 0 || size > maxPart {
		return nil, fmt.Errorf("embedded object of %d bytes", size)
	}
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, int64(size)))
}

// objectPoolEntry finds a Word document's embedded object by the id its
// text records for it.
func objectPoolEntry(root *cfb.Entry, id int) (*cfb.Entry, error) {
	pool := root.Child("ObjectPool")
	if pool == nil {
		return nil, errNoObject
	}
	if e := pool.Child(fmt.Sprintf("_%d", id)); e != nil {
		return e, nil
	}
	return nil, errNoObject
}
