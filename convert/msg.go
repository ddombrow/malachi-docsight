package convert

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

// MAPI property ids ([MS-OXPROPS]) an email's Markdown uses.
const (
	propSubject         = 0x0037
	propClientSubmit    = 0x0039 // when it was sent
	propSenderName      = 0x0C1A
	propSenderEmail     = 0x0C1F
	propSenderSMTP      = 0x5D01
	propRecipientType   = 0x0C15 // 1 To, 2 Cc, 3 Bcc
	propDisplayName     = 0x3001
	propEmailAddress    = 0x3003
	propSMTPAddress     = 0x39FE
	propBody            = 0x1000
	propBodyHTML        = 0x1013
	propAttachData      = 0x3701
	propAttachFilename  = 0x3704
	propAttachLongName  = 0x3707
	propMessageCodepage = 0x3FFD
	propInternetCPID    = 0x3FDE
)

// MAPI property types in stream names and the fixed-size property stream.
const (
	ptLong    = 0x0003
	ptSysTime = 0x0040
	ptString8 = 0x001E
	ptUnicode = 0x001F
	ptBinary  = 0x0102
	ptObject  = 0x000D
)

// mapiObject is a message, recipient or attachment: a storage of property
// streams and a stream of fixed-size properties.
type mapiObject struct {
	e        *cfb.Entry
	fixed    map[int]uint64 // fixed-size properties by id | type<<16
	codepage int
}

func newMAPIObject(e *cfb.Entry, headerSize int) *mapiObject {
	o := &mapiObject{e: e, fixed: map[int]uint64{}}
	if s := e.Child("__properties_version1.0"); s != nil {
		if data, err := s.Read(); err == nil {
			for off := headerSize; off+16 <= len(data); off += 16 {
				tag := binary.LittleEndian.Uint32(data[off:])
				o.fixed[int(tag>>16)|int(tag&0xFFFF)<<16] = binary.LittleEndian.Uint64(data[off+8:])
			}
		}
	}
	return o
}

func (o *mapiObject) long(id int) int {
	return int(int32(uint32(o.fixed[id|ptLong<<16])))
}

func (o *mapiObject) stream(id, typ int) []byte {
	s := o.e.Child(fmt.Sprintf("__substg1.0_%04X%04X", id, typ))
	if s == nil || !s.IsStream {
		return nil
	}
	b, _ := s.Read()
	return b
}

// str reads a string property, stored as UTF-16 or in the message's code
// page, whichever the message was saved with.
func (o *mapiObject) str(id int) string {
	if b := o.stream(id, ptUnicode); b != nil {
		return strings.TrimRight(utf16LE(b), "\x00")
	}
	if b := o.stream(id, ptString8); b != nil {
		return strings.TrimRight(decodeCodepage(b, o.codepage), "\x00")
	}
	return ""
}

func utf16LE(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

// decodeCodepage decodes 8-bit text in a Windows code page, guessing when
// the page is unknown.
func decodeCodepage(b []byte, cp int) string {
	names := map[int]string{932: "shift_jis", 936: "gbk", 949: "euc-kr", 950: "big5", 20127: "us-ascii",
		28591: "iso-8859-1", 65001: "utf-8", 54936: "gb18030", 51932: "euc-jp", 50220: "iso-2022-jp"}
	name := names[cp]
	if name == "" && cp >= 1250 && cp <= 1258 {
		name = fmt.Sprintf("windows-%d", cp)
	}
	if enc, _ := charset.Lookup(name); enc != nil {
		if out, err := enc.NewDecoder().Bytes(b); err == nil {
			return string(out)
		}
	}
	return string(decodeText(b, ""))
}

// filetime converts a Windows FILETIME (100ns ticks since 1601).
func filetime(v uint64) time.Time {
	const epochDiff = 116444736000000000 // 1601 to 1970, in ticks
	if v < epochDiff {
		return time.Time{}
	}
	return time.Unix(0, int64(v-epochDiff)*100).UTC()
}

// isMSG tells an Outlook message from other compound files.
func isMSG(f *cfb.File) bool {
	for _, c := range f.Root().Children() {
		if strings.HasPrefix(c.Name, "__substg1.0_") {
			return true
		}
	}
	return false
}

func convertMSG(ctx context.Context, in Input) (Result, error) {
	f, err := cfb.Open(in.Reader, in.Size)
	if err != nil {
		return Result{}, err
	}
	if !isMSG(f) {
		return Result{}, fmt.Errorf("%w: compound file is not an Outlook message", ErrUnsupported)
	}
	md, subject := msgMarkdown(ctx, f.Root(), 32)
	return Result{Markdown: md, Title: subject}, nil
}

// msgMarkdown renders a message storage: its headers, body and
// attachments. A top-level message's property stream has a 32-byte header;
// an attached message's, 24.
func msgMarkdown(ctx context.Context, root *cfb.Entry, headerSize int) (string, string) {
	m := newMAPIObject(root, headerSize)
	m.codepage = m.long(propMessageCodepage)
	if m.codepage == 0 {
		m.codepage = m.long(propInternetCPID)
	}

	from := m.str(propSenderSMTP)
	if from == "" {
		from = m.str(propSenderEmail)
	}
	if name := m.str(propSenderName); name != "" && name != from {
		if from == "" {
			from = name
		} else {
			from += " (" + name + ")"
		}
	}
	var to, cc, bcc []string
	var attachments []*mapiObject
	for _, c := range root.Children() {
		switch {
		case strings.HasPrefix(c.Name, "__recip_version1.0_"):
			r := newMAPIObject(c, 8)
			r.codepage = m.codepage
			addr := r.str(propSMTPAddress)
			if addr == "" {
				addr = r.str(propEmailAddress)
			}
			if name := r.str(propDisplayName); name != "" && name != addr {
				if addr == "" {
					addr = name
				} else {
					addr += " (" + name + ")"
				}
			}
			switch r.long(propRecipientType) {
			case 2:
				cc = append(cc, addr)
			case 3:
				bcc = append(bcc, addr)
			default:
				to = append(to, addr)
			}
		case strings.HasPrefix(c.Name, "__attach_version1.0_"):
			a := newMAPIObject(c, 8)
			a.codepage = m.codepage
			attachments = append(attachments, a)
		}
	}
	subject := m.str(propSubject)
	var fields []string
	add := func(label, v string) {
		if v != "" {
			fields = append(fields, fmt.Sprintf("**%s:** %s", label, v))
		}
	}
	add("From", from)
	add("To", strings.Join(to, ", "))
	add("Cc", strings.Join(cc, ", "))
	add("Bcc", strings.Join(bcc, ", "))
	if t := filetime(m.fixed[propClientSubmit|ptSysTime<<16]); !t.IsZero() {
		add("Date", t.Format(time.RFC1123Z))
	}
	add("Subject", subject)

	body := strings.TrimSpace(strings.ReplaceAll(m.str(propBody), "\r\n", "\n"))
	if body == "" {
		// An HTML-only message: its body as Markdown.
		h := m.stream(propBodyHTML, ptBinary)
		if h == nil {
			h = []byte(m.str(propBodyHTML))
		}
		if len(h) > 0 {
			if r, err := charset.NewReader(bytes.NewReader(h), "text/html"); err == nil {
				if doc, err := html.Parse(r); err == nil {
					body, _ = htmlToMarkdown(ctx, doc)
					body = strings.TrimSpace(body)
				}
			}
		}
	}
	blocks := []string{"# Email Message", strings.Join(fields, "\n"), "## Content", body}
	if len(attachments) > 0 {
		blocks = append(blocks, "## Attachments")
		for _, a := range attachments {
			blocks = append(blocks, attachmentMarkdown(ctx, a))
		}
	}
	return joinBlocks(blocks), subject
}

// attachmentMarkdown converts an attached file, or an attached message,
// under a heading with its name.
func attachmentMarkdown(ctx context.Context, a *mapiObject) string {
	name := a.str(propAttachLongName)
	if name == "" {
		name = a.str(propAttachFilename)
	}
	if obj := a.e.Child(fmt.Sprintf("__substg1.0_%04X%04X", propAttachData, ptObject)); obj != nil && !obj.IsStream {
		if name == "" {
			name = "attached message"
		}
		depth, _ := ctx.Value(nestingKey{}).(int)
		if depth >= maxNesting {
			return "### " + name + "\n\n(not converted: nested too deeply)"
		}
		md, _ := msgMarkdown(context.WithValue(ctx, nestingKey{}, depth+1), obj, 24)
		return "### " + name + "\n\n" + md
	}
	if name == "" {
		name = "attachment"
	}
	data := a.stream(propAttachData, ptBinary)
	if data == nil {
		return "### " + name + "\n\n(no data)"
	}
	depth, _ := ctx.Value(nestingKey{}).(int)
	if depth >= maxNesting {
		return "### " + name + "\n\n(not converted: nested too deeply)"
	}
	res, err := Convert(context.WithValue(ctx, nestingKey{}, depth+1),
		Input{Name: name, Reader: bytes.NewReader(data), Size: int64(len(data))})
	switch {
	case errors.Is(err, ErrUnsupported):
		return fmt.Sprintf("### %s\n\n(%d bytes, not converted: unsupported format)", name, len(data))
	case err != nil:
		return fmt.Sprintf("### %s\n\n(%d bytes, not converted: %v)", name, len(data), err)
	}
	return "### " + name + "\n\n" + res.Markdown
}
