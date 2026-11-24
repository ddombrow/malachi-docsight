package convert

import (
	"strings"
	"testing"
)

func TestDehyphenate(t *testing.T) {
	v := newVocab()
	v.add("The bit-rate varies. TraceMonkey records. A bit-rate again. Addison-Wesley.")
	for _, tc := range []struct{ in, want string }{
		// Typesetter breaks lose the hyphen.
		{"is de-\nfined as", "is defined as"},
		{"implemen-\ntation of re-\nsearch", "implementation of research"},
		// The document writes "bit-rate", so the hyphen stays.
		{"the bit-\nrate is", "the bit-rate is"},
		// Already hyphenated before the break.
		{"state-of-the-\nart work", "state-of-the-art work"},
		// Capitals: joined as the document writes the word elsewhere...
		{"so Trace-\nMonkey starts", "so TraceMonkey starts"},
		{"from Addison-\nWesley 1985", "from Addison-Wesley 1985"},
		// ...and left alone without evidence.
		{"in Anglo-\nAmerican history", "in Anglo-\nAmerican history"},
		// Not a word break.
		{"values 1-\n3 and", "values 1-\n3 and"},
		{"a dash -\nthen", "a dash -\nthen"},
		{"ends here-\n", "ends here-\n"},
		// Soft hyphens always go, at a break or not.
		{"hy\u00adphen\u00ad\nation", "hyphenation"},
		{"U+2010 hy\u2010\nphen", "U+2010 hyphen"},
		// Trailing spaces after the hyphen do not hide it.
		{"spa- \n  ces", "spaces"},
	} {
		got := strings.Join(dehyphenate(strings.Split(tc.in, "\n"), v), "\n")
		if got != tc.want {
			t.Errorf("%q:\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}
