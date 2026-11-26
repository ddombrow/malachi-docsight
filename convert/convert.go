// Package convert turns documents into Markdown for language models.
//
// Convert picks a converter from the input's MIME type, falling back to its
// file extension and then to its content, and returns Markdown that keeps the
// structure a model can use: headings, lists, tables, links and slide notes.
// Styling that carries no meaning (fonts, colors, positions) is dropped.
package convert

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrUnsupported is returned, wrapped, for a format no converter handles.
var ErrUnsupported = errors.New("unsupported format")

// ErrNoText is returned, wrapped, when a document converts but holds no text,
// such as a PDF of scanned pages.
var ErrNoText = errors.New("no text found")

// ErrPasswordRequired is returned, wrapped, for an encrypted document that
// does not open without a password; ErrWrongPassword when the password
// given does not open it either.
var (
	ErrPasswordRequired = errors.New("encrypted, and needs a password to open")
	ErrWrongPassword    = errors.New("wrong password")
)

// Input is a document to convert.
type Input struct {
	// Name is the document's file name, path or URL. Only its extension is
	// used, to help detect the format; it may be empty.
	Name string
	// MIME is the document's media type when the caller knows it, such as an
	// HTTP Content-Type. Parameters are ignored. It may be empty.
	MIME string
	// Password opens an encrypted document (a PDF); most open without one.
	Password string
	// Reader reads the document, which is Size bytes long.
	Reader io.ReaderAt
	Size   int64
}

// Result is a converted document.
type Result struct {
	Markdown string
	// Title is the document's own title when it records one, else empty.
	Title string
	// MIME is the format the document was converted as.
	MIME string
}

type convertFunc func(ctx context.Context, in Input) (Result, error)

// converters maps a MIME type to the function that converts it. It is set
// in init because the ZIP converter calls Convert, which reads it.
var converters map[string]convertFunc

func init() {
	converters = map[string]convertFunc{
		mimePDF:   convertPDF,
		mimeDOCX:  convertDOCX,
		mimePPTX:  convertPPTX,
		mimeXLSX:  convertXLSX,
		mimeEPUB:  convertEPUB,
		mimeHTML:  convertHTML,
		mimeXHTML: convertHTML,
		mimeCSV:   convertCSV,
		mimeTSV:   convertCSV,
		mimeJSON:  convertJSON,
		mimeXML:   convertXML,
		mimeIPYNB: convertNotebook,
		mimeRSS:   convertFeed,
		mimeAtom:  convertFeed,
		mimeZip:   convertZip,
		mimeMSG:   convertMSG,
		mimeXLS:   convertXLS,
		mimeDOC:   convertDOC,
		mimePPT:   convertPPT,
	}
}

// convertJSON converts a Jupyter notebook as one, and other JSON as text.
func convertJSON(ctx context.Context, in Input) (Result, error) {
	if b, err := readAll(in); err == nil && isNotebook(b) {
		return convertNotebook(ctx, in)
	}
	return convertText(ctx, in)
}

// convertXML converts an RSS or Atom feed as one, and other XML as text.
func convertXML(ctx context.Context, in Input) (Result, error) {
	if b, err := readAll(in); err == nil && feedRoot(b) != "" {
		return convertFeed(ctx, in)
	}
	return convertText(ctx, in)
}

// Convert converts in to Markdown.
func Convert(ctx context.Context, in Input) (res Result, err error) {
	mime := Detect(in)
	fn := converters[mime]
	switch {
	case fn != nil:
	case strings.HasPrefix(mime, "text/"):
		fn = convertText
	case strings.HasPrefix(mime, "image/"):
		fn = convertImage
	case strings.HasPrefix(mime, "audio/"), strings.HasPrefix(mime, "video/"):
		fn = convertMedia
	}
	if fn == nil {
		return Result{}, fmt.Errorf("%w: %s", ErrUnsupported, mime)
	}
	// Parsers of untrusted files can panic on input they never expected;
	// a bad document must not take the server down with it.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("convert %s: malformed document: %v", mime, r)
		}
	}()
	res, err = fn(ctx, in)
	if err != nil {
		return Result{}, err
	}
	res.MIME = mime
	// Whatever a format holds, the Markdown is UTF-8.
	res.Markdown = strings.ToValidUTF8(strings.TrimSpace(res.Markdown), "\uFFFD") + "\n"
	res.Title = strings.ToValidUTF8(res.Title, "\uFFFD")
	if strings.TrimSpace(res.Markdown) == "" {
		return Result{}, fmt.Errorf("%w in %s", ErrNoText, mime)
	}
	return res, nil
}

// Supported lists the MIME types Convert handles, besides text/*.
func Supported() []string {
	out := make([]string, 0, len(converters))
	for m := range converters {
		out = append(out, m)
	}
	return out
}
