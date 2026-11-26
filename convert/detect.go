package convert

import (
	"archive/zip"
	"bytes"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/ddombrow/malachi-docsight/internal/cfb"
)

const (
	mimePDF   = "application/pdf"
	mimeDOCX  = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mimePPTX  = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	mimeXLSX  = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	mimeEPUB  = "application/epub+zip"
	mimeHTML  = "text/html"
	mimeXHTML = "application/xhtml+xml"
	mimeCSV   = "text/csv"
	mimeTSV   = "text/tab-separated-values"
	mimeJSON  = "application/json"
	mimeXML   = "application/xml"
	mimeText  = "text/plain"
	mimeZip   = "application/zip"
	mimeIPYNB = "application/x-ipynb+json"
	mimeMSG   = "application/vnd.ms-outlook"
	mimeXLS   = "application/vnd.ms-excel"
	mimeDOC   = "application/msword"
	mimePPT   = "application/vnd.ms-powerpoint"
	mimeCFB   = "application/x-ole-storage"
	mimeRSS   = "application/rss+xml"
	mimeAtom  = "application/atom+xml"
	mimeBin   = "application/octet-stream"
)

var byExtension = map[string]string{
	".pdf":      mimePDF,
	".docx":     mimeDOCX,
	".pptx":     mimePPTX,
	".xlsx":     mimeXLSX,
	".epub":     mimeEPUB,
	".html":     mimeHTML,
	".htm":      mimeHTML,
	".xhtml":    mimeXHTML,
	".csv":      mimeCSV,
	".tsv":      mimeTSV,
	".json":     mimeJSON,
	".xml":      mimeXML,
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".txt":      mimeText,
	".ipynb":    mimeIPYNB,
	".rss":      mimeRSS,
	".atom":     mimeAtom,
	".zip":      mimeZip,
	".msg":      mimeMSG,
	".xls":      mimeXLS,
	".doc":      mimeDOC,
	".ppt":      mimePPT,
	".jpg":      "image/jpeg",
	".jpeg":     "image/jpeg",
	".png":      "image/png",
	".gif":      "image/gif",
	".webp":     "image/webp",
	".bmp":      "image/bmp",
	".tif":      "image/tiff",
	".tiff":     "image/tiff",
	".mp3":      "audio/mpeg",
	".m4a":      "audio/mp4",
	".wav":      "audio/wav",
	".flac":     "audio/flac",
	".mp4":      "video/mp4",
	".m4v":      "video/mp4",
	".mov":      "video/quicktime",
}

// generic MIME types say nothing about the format, so detection carries on
// past them.
var generic = map[string]bool{
	"":                             true,
	mimeBin:                        true,
	mimeZip:                        true,
	"text/plain":                   true,
	"application/x-zip-compressed": true,
}

// Detect returns the MIME type in is converted as: the caller's MIME type when
// it is specific, else the one its extension names, else one sniffed from its
// content.
func Detect(in Input) string {
	if m := normalize(in.MIME); !generic[m] {
		return m
	}
	if m, ok := byExtension[strings.ToLower(path.Ext(nameWithoutQuery(in.Name)))]; ok {
		return m
	}
	if m := sniff(in); m != "" {
		return m
	}
	if m := normalize(in.MIME); m != "" {
		return m
	}
	return mimeBin
}

func normalize(m string) string {
	if m == "" {
		return ""
	}
	if parsed, _, err := mime.ParseMediaType(m); err == nil {
		m = parsed
	}
	m = strings.ToLower(m)
	switch m {
	case "application/x-pdf":
		return mimePDF
	case "text/xml":
		return mimeXML
	}
	return m
}

func nameWithoutQuery(name string) string {
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	return name
}

func sniff(in Input) string {
	head := make([]byte, 512)
	n, _ := in.Reader.ReadAt(head, 0)
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return mimePDF
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return sniffZip(in)
	case cfb.Is(head):
		return sniffCFB(in)
	case bytes.HasPrefix(head, []byte("fLaC")):
		return "audio/flac"
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		if string(head[8:11]) == "M4A" {
			return "audio/mp4"
		}
		return "video/mp4"
	}
	trimmed := bytes.TrimLeft(head, " \t\r\n\xef\xbb\xbf")
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		return mimeJSON
	}
	m := normalize(http.DetectContentType(head))
	if m == mimeXML && bytes.Contains(bytes.ToLower(head), []byte("<html")) {
		return mimeXHTML
	}
	return m
}

// sniffCFB tells the compound-file formats apart by their streams.
func sniffCFB(in Input) string {
	f, err := cfb.Open(in.Reader, in.Size)
	if err != nil {
		return mimeCFB
	}
	if isMSG(f) {
		return mimeMSG
	}
	root := f.Root()
	switch {
	case root.Child("Workbook") != nil || root.Child("Book") != nil:
		return mimeXLS
	case root.Child("WordDocument") != nil:
		return mimeDOC
	case root.Child("PowerPoint Document") != nil, root.Child("PP40") != nil:
		return mimePPT
	}
	return mimeCFB
}

// sniffZip tells the zip-based formats apart by the parts they contain.
func sniffZip(in Input) string {
	zr, err := zip.NewReader(in.Reader, in.Size)
	if err != nil {
		return mimeZip
	}
	for _, f := range zr.File {
		switch f.Name {
		case "word/document.xml":
			return mimeDOCX
		case "ppt/presentation.xml":
			return mimePPTX
		case "xl/workbook.xml":
			return mimeXLSX
		case "mimetype":
			rc, err := f.Open()
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(rc, 64))
			rc.Close()
			if strings.TrimSpace(string(b)) == mimeEPUB {
				return mimeEPUB
			}
		}
	}
	return mimeZip
}
