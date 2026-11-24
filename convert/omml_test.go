package convert

import (
	"os"
	"strings"
	"testing"
)

func TestOMML(t *testing.T) {
	const m = `xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"`
	r := func(s string) string { return `<m:r><m:t>` + s + `</m:t></m:r>` }
	for _, tc := range []struct{ xml, want string }{
		{`<m:f><m:num>` + r("a") + `</m:num><m:den>` + r("b+1") + `</m:den></m:f>`, `\frac{a}{b+1}`},
		{`<m:sSup><m:e>` + r("x") + `</m:e><m:sup>` + r("2") + `</m:sup></m:sSup>`, `x^{2}`},
		{`<m:sSubSup><m:e>` + r("x") + `</m:e><m:sub>` + r("i") + `</m:sub><m:sup>` + r("n") + `</m:sup></m:sSubSup>`, `x_{i}^{n}`},
		{`<m:rad><m:radPr><m:degHide m:val="1"/></m:radPr><m:deg/><m:e>` + r("x") + `</m:e></m:rad>`, `\sqrt{x}`},
		{`<m:rad><m:deg>` + r("3") + `</m:deg><m:e>` + r("y") + `</m:e></m:rad>`, `\sqrt[3]{y}`},
		{`<m:nary><m:naryPr><m:chr m:val="∑"/></m:naryPr><m:sub>` + r("i=1") + `</m:sub><m:sup>` + r("n") + `</m:sup><m:e>` + r("i") + `</m:e></m:nary>`, `\sum_{i=1}^{n} i`},
		{`<m:nary><m:sub>` + r("0") + `</m:sub><m:sup>` + r("∞") + `</m:sup><m:e>` + r("f") + `</m:e></m:nary>`, `\int_{0}^{\infty} f`},
		{`<m:d><m:e>` + r("a") + `</m:e><m:e>` + r("b") + `</m:e></m:d>`, `\left(a|b\right)`},
		{`<m:d><m:dPr><m:begChr m:val="{"/><m:endChr m:val=""/></m:dPr><m:e>` + r("x") + `</m:e></m:d>`, `\left\{x\right.`},
		{`<m:func><m:fName>` + r("log") + `</m:fName><m:e>` + r("x") + `</m:e></m:func>`, `\log x`},
		// markitdown's cases: an unknown name, and one split across runs.
		{`<m:func><m:fName>` + r("custom") + r("Func") + `</m:fName><m:e>` + r("(x)") + `</m:e></m:func>`, `\operatorname{customFunc}(x)`},
		{`<m:func><m:fName>` + r("si") + r("n") + `</m:fName><m:e>` + r("(x)") + `</m:e></m:func>`, `\sin(x)`},
		{`<m:acc><m:accPr><m:chr m:val="̌"/></m:accPr><m:e>` + r("x") + `</m:e></m:acc>`, `\check{x}`},
		{`<m:bar><m:barPr><m:pos m:val="top"/></m:barPr><m:e>` + r("z") + `</m:e></m:bar>`, `\overline{z}`},
		{`<m:m><m:mr><m:e>` + r("1") + `</m:e><m:e>` + r("0") + `</m:e></m:mr><m:mr><m:e>` + r("0") + `</m:e><m:e>` + r("1") + `</m:e></m:mr></m:m>`, `\begin{matrix}1 & 0 \\ 0 & 1\end{matrix}`},
		// Math italic letters become plain ones, ℎ included.
		{r("ℎ(𝑥)=𝑔(𝑥)"), `h(x)=g(x)`},
		{r("α≤β"), `\alpha \le \beta`},
		{`<m:r><m:rPr><m:nor/></m:rPr><m:t>if x</m:t></m:r>`, `\text{if x}`},
	} {
		root, err := parseXML([]byte(`<m:oMath ` + m + `>` + tc.xml + `</m:oMath>`))
		if err != nil {
			t.Fatal(err)
		}
		if got := ommlLaTeX(root.child("oMath")); got != tc.want {
			t.Errorf("%s\n got %s\nwant %s", tc.xml, got, tc.want)
		}
	}
}

func TestDOCXEquationsAndComments(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile("testdata/markitdown/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return conv(t, name, data).Markdown
	}
	eq := read("equations.docx")
	for _, want := range []string{"For $m=1$,", `$$\sin\theta=\frac{m\lambda}{a}`, `$\theta=\sin^{-1}\left(2.2\times{10}^{-4}\right)`} {
		if !strings.Contains(eq, want) {
			t.Errorf("equations: missing %q in:\n%s", want, eq)
		}
	}
	// markitdown's DOCX_COMMENT_TEST_STRINGS, comments as footnotes.
	c := read("test_with_comment.docx")
	for _, want := range []string{"# Abstract", "# Introduction", "## d666f1f7-46cb-42bd-9a39-9a39cf2a509f",
		"LLM applications[^c1]", "[^c1]: **Unknown Author:** This is a test comment. 12df-321a",
		"[^c2]: **Unknown Author:** Yet another comment in the doc. 55yiyi-asd09"} {
		if !strings.Contains(c, want) {
			t.Errorf("comments: missing %q", want)
		}
	}
}
