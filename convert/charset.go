package convert

import (
	"bytes"
	"mime"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
)

// candidates are the legacy encodings tried, in order, on text that is not
// UTF-8 and declares no charset: the multi-byte East Asian encodings first,
// whose byte patterns rarely decode cleanly by chance, then Windows-1252,
// which decodes anything.
var candidates = []encoding.Encoding{
	japanese.ShiftJIS, japanese.EUCJP, simplifiedchinese.GB18030,
	traditionalchinese.Big5, korean.EUCKR,
}

// decodeText returns text as UTF-8: by its byte order mark, else as the
// MIME type's declared charset, else as UTF-8 if it is valid, else in the
// legacy encoding it decodes best in.
func decodeText(b []byte, mimeType string) []byte {
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		return b[3:]
	case bytes.HasPrefix(b, []byte("\xff\xfe")), bytes.HasPrefix(b, []byte("\xfe\xff")):
		if out, err := unicodeenc.UTF16(unicodeenc.BigEndian, unicodeenc.ExpectBOM).NewDecoder().Bytes(b); err == nil {
			return out
		}
	}
	if _, params, err := mime.ParseMediaType(mimeType); err == nil && params["charset"] != "" {
		if enc, _ := charset.Lookup(params["charset"]); enc != nil {
			if out, err := enc.NewDecoder().Bytes(b); err == nil {
				return out
			}
		}
	}
	if utf8.Valid(b) {
		return b
	}
	best, bestScore := []byte(nil), 0.0
	for _, enc := range candidates {
		out, err := enc.NewDecoder().Bytes(b)
		if err != nil {
			continue
		}
		if s := plausibility(out); s > bestScore {
			best, bestScore = out, s
		}
	}
	if bestScore >= 0.98 {
		return best
	}
	out, _ := charmap.Windows1252.NewDecoder().Bytes(b)
	return out
}

// plausibility is the share of characters in text that a real document
// would contain: letters, digits, punctuation, spaces, CJK; not the
// replacement character, controls or private-use code points a wrong
// decoding produces.
func plausibility(text []byte) float64 {
	good, n := 0, 0
	for _, r := range string(text) {
		n++
		switch {
		case r == utf8.RuneError, unicode.Is(unicode.Co, r):
		case r == '\n' || r == '\r' || r == '\t':
			good++
		case unicode.IsControl(r):
		case unicode.IsLetter(r), unicode.IsDigit(r), unicode.IsPunct(r), unicode.IsSpace(r), unicode.IsSymbol(r):
			good++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(good) / float64(n)
}
