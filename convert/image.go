package convert

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif" // register decoders for DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode/utf16"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// An image's Markdown is what it says about itself: size, and the title,
// description, keywords, author, date, camera and place its EXIF, XMP and
// PNG text record. Describing the picture is for the model looking at it;
// markitdown does that with an optional LLM call, which a harness whose
// model can see images does not need.

// imageMeta is metadata gathered from an image's EXIF, XMP and text chunks.
type imageMeta struct {
	title, description, keywords, author, created, camera, gps, comment, software string
}

// set fills a field the first time a source gives it.
func set(field *string, v string) {
	v = strings.TrimSpace(strings.TrimRight(v, "\x00"))
	if *field == "" && v != "" {
		*field = v
	}
}

func convertImage(_ context.Context, in Input) (Result, error) {
	b, err := readAll(in)
	if err != nil {
		return Result{}, err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	var m imageMeta
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8}):
		jpegMeta(b, &m)
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		pngMeta(b, &m)
	case len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		webpMeta(b, &m)
	case bytes.HasPrefix(b, []byte("II*\x00")) || bytes.HasPrefix(b, []byte("MM\x00*")):
		exifMeta(b, &m)
	}
	var lines []string
	add := func(label, v string) {
		if v != "" {
			lines = append(lines, fmt.Sprintf("**%s:** %s", label, strings.Join(strings.Fields(v), " ")))
		}
	}
	if err == nil {
		add("Size", fmt.Sprintf("%d × %d pixels (%s)", cfg.Width, cfg.Height, strings.ToUpper(format)))
	}
	add("Title", m.title)
	add("Description", m.description)
	add("Keywords", m.keywords)
	add("Author", m.author)
	add("Created", m.created)
	add("Camera", m.camera)
	add("Location", m.gps)
	add("Comment", m.comment)
	add("Software", m.software)
	if len(lines) == 0 {
		return Result{}, fmt.Errorf("%w: not a readable image", ErrUnsupported)
	}
	return Result{Markdown: "# Image\n\n" + strings.Join(lines, "\n"), Title: m.title}, nil
}

// jpegMeta reads a JPEG's APP1 segments (EXIF and XMP) and comments.
func jpegMeta(b []byte, m *imageMeta) {
	for p := 2; p+4 <= len(b); {
		if b[p] != 0xFF {
			return
		}
		marker := b[p+1]
		if marker == 0xD9 || marker == 0xDA { // end, or start of scan data
			return
		}
		if marker >= 0xD0 && marker <= 0xD7 || marker == 0x01 {
			p += 2
			continue
		}
		n := int(binary.BigEndian.Uint16(b[p+2:]))
		if n < 2 || p+2+n > len(b) {
			return
		}
		seg := b[p+4 : p+2+n]
		switch {
		case marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")):
			exifMeta(seg[6:], m)
		case marker == 0xE1 && bytes.HasPrefix(seg, []byte("http://ns.adobe.com/xap/1.0/\x00")):
			xmpMeta(seg[29:], m)
		case marker == 0xFE:
			set(&m.comment, string(decodeText(seg, "")))
		}
		p += 2 + n
	}
}

// pngMeta reads a PNG's text chunks, embedded XMP and eXIf chunk.
func pngMeta(b []byte, m *imageMeta) {
	for p := 8; p+12 <= len(b); {
		n := int(binary.BigEndian.Uint32(b[p:]))
		typ := string(b[p+4 : p+8])
		if n < 0 || p+12+n > len(b) {
			return
		}
		data := b[p+8 : p+8+n]
		switch typ {
		case "tEXt":
			if k, v, ok := bytes.Cut(data, []byte{0}); ok {
				pngText(string(k), string(decodeText(v, "text/plain; charset=iso-8859-1")), m)
			}
		case "iTXt":
			// keyword\0 compression-flag method lang\0 translated\0 text
			k, rest, ok := bytes.Cut(data, []byte{0})
			if ok && len(rest) >= 2 && rest[0] == 0 { // uncompressed only
				parts := bytes.SplitN(rest[2:], []byte{0}, 3)
				if len(parts) == 3 {
					if string(k) == "XML:com.adobe.xmp" {
						xmpMeta(parts[2], m)
					} else {
						pngText(string(k), string(parts[2]), m)
					}
				}
			}
		case "eXIf":
			exifMeta(data, m)
		case "IEND":
			return
		}
		p += 12 + n
	}
}

func pngText(key, v string, m *imageMeta) {
	switch strings.ToLower(key) {
	case "title":
		set(&m.title, v)
	case "description":
		set(&m.description, v)
	case "author":
		set(&m.author, v)
	case "comment":
		set(&m.comment, v)
	case "creation time":
		set(&m.created, v)
	case "software":
		set(&m.software, v)
	}
}

// webpMeta reads the EXIF and XMP chunks of an extended WebP.
func webpMeta(b []byte, m *imageMeta) {
	for p := 12; p+8 <= len(b); {
		typ := string(b[p : p+4])
		n := int(binary.LittleEndian.Uint32(b[p+4:]))
		if n < 0 || p+8+n > len(b) {
			return
		}
		data := b[p+8 : p+8+n]
		switch typ {
		case "EXIF":
			exifMeta(bytes.TrimPrefix(data, []byte("Exif\x00\x00")), m)
		case "XMP ":
			xmpMeta(data, m)
		}
		p += 8 + n + n%2
	}
}

// xmpMeta reads Dublin Core and common XMP properties, written as
// elements or as attributes of rdf:Description.
func xmpMeta(b []byte, m *imageMeta) {
	root, err := parseXML(b)
	if err != nil {
		return
	}
	values := func(local string) []string {
		var out []string
		for _, n := range root.all(local) {
			if lis := n.all("li"); len(lis) > 0 {
				for _, li := range lis {
					out = append(out, strings.TrimSpace(li.str()))
				}
			} else if t := strings.TrimSpace(n.str()); t != "" {
				out = append(out, t)
			}
		}
		for _, d := range root.all("Description") {
			if v := d.attr(local); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	first := func(local string) string {
		if v := values(local); len(v) > 0 {
			return v[0]
		}
		return ""
	}
	set(&m.title, first("title"))
	set(&m.description, first("description"))
	set(&m.description, first("Headline"))
	set(&m.keywords, strings.Join(values("subject"), ", "))
	set(&m.author, strings.Join(values("creator"), ", "))
	set(&m.author, first("Author"))
	set(&m.created, first("DateCreated"))
	set(&m.created, first("CreateDate"))
	set(&m.software, first("CreatorTool"))
}

// exifMeta reads the TIFF structure of EXIF data: IFD0, the EXIF
// sub-directory and the GPS directory.
func exifMeta(b []byte, m *imageMeta) {
	if len(b) < 8 {
		return
	}
	var bo binary.ByteOrder
	switch string(b[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return
	}
	type entry struct {
		typ, count int
		data       []byte
	}
	readIFD := func(off int) map[int]entry {
		out := map[int]entry{}
		if off < 8 || off+2 > len(b) {
			return out
		}
		n := int(bo.Uint16(b[off:]))
		sizes := map[int]int{1: 1, 2: 1, 3: 2, 4: 4, 5: 8, 7: 1, 9: 4, 10: 8}
		for i := 0; i < n && off+2+12*i+12 <= len(b); i++ {
			e := b[off+2+12*i:]
			tag, typ, count := int(bo.Uint16(e)), int(bo.Uint16(e[2:])), int(bo.Uint32(e[4:]))
			size := sizes[typ] * count
			if size <= 0 || size > 1<<20 {
				continue
			}
			var data []byte
			if size <= 4 {
				data = e[8 : 8+size]
			} else if v := int(bo.Uint32(e[8:])); v+size <= len(b) && v >= 0 {
				data = b[v : v+size]
			}
			out[tag] = entry{typ, count, data}
		}
		return out
	}
	str := func(e entry) string {
		if e.typ != 2 {
			return ""
		}
		return string(decodeText(bytes.TrimRight(e.data, "\x00"), ""))
	}
	// XP* tags (Windows) are UTF-16LE in BYTE arrays.
	ucs2 := func(e entry) string {
		if len(e.data) < 2 {
			return ""
		}
		u := make([]uint16, len(e.data)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(e.data[2*i:])
		}
		return strings.TrimRight(string(utf16.Decode(u)), "\x00")
	}
	rational := func(e entry, i int) float64 {
		if e.typ != 5 || len(e.data) < 8*(i+1) {
			return 0
		}
		num, den := bo.Uint32(e.data[8*i:]), bo.Uint32(e.data[8*i+4:])
		if den == 0 {
			return 0
		}
		return float64(num) / float64(den)
	}
	ifd0 := readIFD(int(bo.Uint32(b[4:])))
	set(&m.title, ucs2(ifd0[0x9C9B]))
	set(&m.description, str(ifd0[0x010E]))
	set(&m.comment, ucs2(ifd0[0x9C9C]))
	set(&m.author, str(ifd0[0x013B]))
	set(&m.author, ucs2(ifd0[0x9C9D]))
	set(&m.keywords, strings.ReplaceAll(ucs2(ifd0[0x9C9E]), ";", ", "))
	set(&m.software, str(ifd0[0x0131]))
	if mk, md := str(ifd0[0x010F]), str(ifd0[0x0110]); mk != "" || md != "" {
		cam := md
		if !strings.HasPrefix(strings.ToLower(md), strings.ToLower(mk)) {
			cam = strings.TrimSpace(mk + " " + md)
		}
		set(&m.camera, cam)
	}
	if e, ok := ifd0[0x8769]; ok && len(e.data) == 4 {
		sub := readIFD(int(bo.Uint32(e.data)))
		set(&m.created, exifDate(str(sub[0x9003])))
		set(&m.created, exifDate(str(sub[0x9004])))
	}
	set(&m.created, exifDate(str(ifd0[0x0132])))
	if e, ok := ifd0[0x8825]; ok && len(e.data) == 4 {
		g := readIFD(int(bo.Uint32(e.data)))
		lat, lon := g[0x0002], g[0x0004]
		if lat.typ == 5 && lon.typ == 5 {
			deg := func(e entry) float64 { return rational(e, 0) + rational(e, 1)/60 + rational(e, 2)/3600 }
			la, lo := deg(lat), deg(lon)
			if strings.HasPrefix(str(g[0x0001]), "S") {
				la = -la
			}
			if strings.HasPrefix(str(g[0x0003]), "W") {
				lo = -lo
			}
			set(&m.gps, fmt.Sprintf("%.6f, %.6f", la, lo))
		}
	}
}

// exifDate turns EXIF's "2024:03:14 22:10:00" into "2024-03-14 22:10:00".
func exifDate(s string) string {
	if len(s) >= 10 && s[4] == ':' && s[7] == ':' {
		return s[:4] + "-" + s[5:7] + "-" + s[8:]
	}
	return s
}
