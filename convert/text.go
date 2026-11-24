package convert

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// maxText bounds how much of a plain-text format is read into memory.
const maxText = 256 << 20

func readAll(in Input) ([]byte, error) {
	if in.Size > maxText {
		return nil, fmt.Errorf("file larger than %d MB", maxText>>20)
	}
	b, err := io.ReadAll(io.NewSectionReader(in.Reader, 0, in.Size))
	if err != nil {
		return nil, err
	}
	return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), nil
}

// readText reads a text format as UTF-8, whatever charset it is in. Data
// that is not text (NUL bytes outside UTF-16, or no plausible decoding)
// is unsupported.
func readText(in Input) ([]byte, error) {
	b, err := readAll(in)
	if err != nil {
		return nil, err
	}
	out := decodeText(b, in.MIME)
	if bytes.IndexByte(out, 0) >= 0 || (!utf8.Valid(b) && plausibility(out) < 0.9) {
		return nil, fmt.Errorf("%w: not text", ErrUnsupported)
	}
	return out, nil
}

// convertText passes text formats through: Markdown, plain text, JSON and XML
// read fine as they are.
func convertText(_ context.Context, in Input) (Result, error) {
	b, err := readText(in)
	if err != nil {
		return Result{}, err
	}
	return Result{Markdown: string(b)}, nil
}

func convertCSV(_ context.Context, in Input) (Result, error) {
	b, err := readText(in)
	if err != nil {
		return Result{}, err
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if Detect(in) == mimeTSV {
		r.Comma = '\t'
	}
	var rows [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Result{}, fmt.Errorf("csv: %w", err)
		}
		rows = append(rows, rec)
	}
	return Result{Markdown: mdTable(rows)}, nil
}
