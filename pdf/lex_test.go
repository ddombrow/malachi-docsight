package pdf

import (
	"bytes"
	"compress/zlib"
	"testing"
)

func TestParseObjects(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Object
	}{
		{`(a\ b)`, String("a b")}, // unknown escape: only the backslash goes (pdfminer drops both)
		{`(a\(b\)c\\d)`, String(`a(b)c\d`)},
		{`(x\101\7y)`, String("xA\x07y")},
		{"(line\\\ncont)", String("linecont")},
		{`(a(b)c)`, String("a(b)c")},
		{`<0102 0F1>`, String("\x01\x02\x0f\x10")}, // odd digit: a 0 follows (pdfminer reads 0x01)
		{`/A#20B`, Name("A B")},
		{`1e2`, 100.0}, // exponent form, as pdf.js and Acrobat read it
		{`--5`, 5},
		{`-.5`, -0.5},
		{`12 0 R`, Ref{12, 0}},
		{`[1 2 R]`, Array{1, 2, Keyword("R")}},
		{`<< /K /V /N null >>`, Dict{"K": Name("V")}},
		{`[1 [2] << /A 3 >>]`, Array{1, Array{2}, Dict{"A": 3}}},
	} {
		p := &parser{b: []byte(tc.in)}
		got, err := p.object(0)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if Format(got) != Format(tc.want) {
			t.Errorf("%s = %s, want %s", tc.in, Format(got), Format(tc.want))
		}
	}
}

func TestDeepNestingIsRefused(t *testing.T) {
	p := &parser{b: bytes.Repeat([]byte("["), 10000)}
	if _, err := p.object(0); err == nil {
		t.Fatal("parsed 10000 nested arrays")
	}
}

func TestOpsSkipsInlineImages(t *testing.T) {
	content := "BT (a) Tj ET BI /W 2 /H 1 /BPC 8 /CS /G ID \x00EI\xffx EI\nBT (b) Tj ET"
	var got []string
	Ops([]byte(content), func(op Op) bool {
		got = append(got, string(op.Name))
		return true
	})
	want := "BT Tj ET BI BT Tj ET"
	if s := join(got); s != want {
		t.Errorf("ops = %s, want %s", s, want)
	}
}

func join(s []string) string {
	var b bytes.Buffer
	for i, x := range s {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(x)
	}
	return b.String()
}

func TestFilters(t *testing.T) {
	// "hello" in LZW with EarlyChange: 256 clear, h e l l o, 257 end.
	codes := []int{256, 'h', 'e', 'l', 'l', 'o', 257}
	var bits uint64
	n := 0
	var lzw []byte
	for _, c := range codes {
		bits = bits<<9 | uint64(c)
		n += 9
		for n >= 8 {
			lzw = append(lzw, byte(bits>>(n-8)))
			n -= 8
		}
	}
	if n > 0 {
		lzw = append(lzw, byte(bits<<(8-n)))
	}
	for name, tc := range map[string]struct {
		filter Name
		parms  Dict
		in     string
		want   string
	}{
		"hex":       {"ASCIIHexDecode", nil, "68 65 6C6c6\n>", "hell`"},
		"a85":       {"ASCII85Decode", nil, "<~BOu!rDZ~>", "hello"},
		"a85 z":     {"ASCII85Decode", nil, "z~>", "\x00\x00\x00\x00"},
		"runlength": {"RunLengthDecode", nil, "\x02abc\xfeZ\x80", "abcZZZ"},
		"lzw":       {"LZWDecode", nil, string(lzw), "hello"},
		"png up": {"FlateDecode", Dict{"Predictor": 12, "Columns": 2},
			string(zlibOf("\x02\x01\x02\x02\x01\x01")), "\x01\x02\x02\x03"},
	} {
		s := &Stream{Dict: Dict{"Filter": tc.filter}, raw: []byte(tc.in)}
		if tc.parms != nil {
			s.Dict["DecodeParms"] = tc.parms
		}
		got, err := s.Decode()
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

func zlibOf(s string) []byte {
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}
