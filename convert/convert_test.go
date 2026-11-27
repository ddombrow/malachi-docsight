package convert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func docxOf(t *testing.T, body string) []byte {
	t.Helper()
	return zipOf(t, map[string]string{
		"_rels/.rels":                  rels(relEntry("rId1", "officeDocument", "word/document.xml")),
		"docProps/core.xml":            core("Quarterly Report"),
		"word/document.xml":            `<?xml version="1.0"?><w:document ` + nsW + `><w:body>` + body + `</w:body></w:document>`,
		"word/_rels/document.xml.rels": rels(`<Relationship Id="rLink" Type="` + relT + `hyperlink" Target="https://example.com/a b" TargetMode="External"/>`),
		"word/styles.xml": `<?xml version="1.0"?><w:styles ` + nsW + `>
			<w:style w:type="paragraph" w:styleId="Titre1"><w:name w:val="heading 1"/></w:style>
			<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/></w:style>
			<w:style w:type="paragraph" w:styleId="MyHeading"><w:name w:val="My Heading"/><w:basedOn w:val="Heading2"/></w:style>
			<w:style w:type="paragraph" w:styleId="ListBullet"><w:name w:val="List Bullet"/><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr></w:style>
		</w:styles>`,
		"word/numbering.xml": `<?xml version="1.0"?><w:numbering ` + nsW + `>
			<w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:numFmt w:val="bullet"/></w:lvl><w:lvl w:ilvl="1"><w:numFmt w:val="bullet"/></w:lvl></w:abstractNum>
			<w:abstractNum w:abstractNumId="1"><w:lvl w:ilvl="0"><w:numFmt w:val="decimal"/></w:lvl><w:lvl w:ilvl="1"><w:numFmt w:val="lowerLetter"/></w:lvl></w:abstractNum>
			<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
			<w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>
		</w:numbering>`,
	})
}

func para(style, runs string) string {
	ppr := ""
	if style != "" {
		ppr = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	return `<w:p>` + ppr + runs + `</w:p>`
}

func listPara(numID, ilvl, text string) string {
	return `<w:p><w:pPr><w:numPr><w:ilvl w:val="` + ilvl + `"/><w:numId w:val="` + numID + `"/></w:numPr></w:pPr>` + wrun("", text) + `</w:p>`
}

func wrun(props, text string) string {
	if props != "" {
		props = "<w:rPr>" + props + "</w:rPr>"
	}
	return `<w:r>` + props + `<w:t xml:space="preserve">` + text + `</w:t></w:r>`
}

// w:caps shows text in capitals, as the .doc reader does for sprmCFCaps.
func TestDOCXCaps(t *testing.T) {
	res := conv(t, "caps.docx", docxOf(t, para("", wrun("", "The word is: ")+wrun("<w:caps/>", "capitalized")+wrun(`<w:caps w:val="0"/>`, "."))))
	wantMarkdown(t, res.Markdown, "The word is: CAPITALIZED.")
}

// A text box is drawn as DrawingML with a VML copy for older readers: its
// content comes once, after the paragraph holding it, tables and all.
func TestDOCXTextBox(t *testing.T) {
	box := `<w:txbxContent><w:p>` + wrun("<w:b/>", "Contact") + `</w:p><w:tbl><w:tr><w:tc><w:p>` + wrun("", "Phone") +
		`</w:p></w:tc><w:tc><w:p>` + wrun("", "555 0100") + `</w:p></w:tc></w:tr></w:tbl></w:txbxContent>`
	drawing := `<w:r><mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006">` +
		`<mc:Choice Requires="wps"><w:drawing><wp:anchor xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing">` +
		`<a:graphic xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><a:graphicData>` +
		`<wps:wsp xmlns:wps="http://schemas.microsoft.com/office/word/2010/wordprocessingShape"><wps:txbx>` + box +
		`</wps:txbx></wps:wsp></a:graphicData></a:graphic></wp:anchor></w:drawing></mc:Choice>` +
		`<mc:Fallback><w:pict><v:shape xmlns:v="urn:schemas-microsoft-com:vml"><v:textbox>` + box +
		`</v:textbox></v:shape></w:pict></mc:Fallback></mc:AlternateContent></w:r>`
	body := para("", wrun("", "Before the box.")+drawing) + para("", wrun("", "After it."))
	res := conv(t, "box.docx", docxOf(t, body))
	wantMarkdown(t, res.Markdown, `
Before the box.

**Contact**

| Phone | 555 0100 |
| --- | --- |

After it.
`)
}

func TestDOCX(t *testing.T) {
	body := para("Titre1", wrun("<w:b/>", "Results")) +
		para("", wrun("", "Revenue grew ")+wrun("<w:b/>", "twelve")+wrun("<w:b/>", " percent")+wrun("", ", see ")+
			`<w:hyperlink r:id="rLink">`+wrun("", "the appendix")+`</w:hyperlink>`+wrun(`<w:i/>`, " now")+
			`<w:del><w:r><w:delText>removed</w:delText></w:r></w:del>`+wrun(`<w:b w:val="0"/>`, ".")) +
		para("MyHeading", wrun("", "Details")) +
		para("ListBullet", wrun("", "first bullet")) +
		listPara("1", "1", "nested bullet") +
		listPara("2", "0", "step one") +
		listPara("2", "1", "sub a") +
		listPara("2", "1", "sub b") +
		listPara("2", "0", "step two") +
		listPara("2", "1", "sub a again") +
		para("", "") +
		`<w:tbl>
			<w:tr><w:tc><w:p>` + wrun("", "Region") + `</w:p></w:tc><w:tc><w:p>` + wrun("", "Q1|Q2") + `</w:p></w:tc></w:tr>
			<w:tr><w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p>` + wrun("", "North") + `</w:p></w:tc><w:tc><w:p>` + wrun("", "10") + `</w:p><w:p>` + wrun("", "12") + `</w:p></w:tc></w:tr>
			<w:tr><w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc><w:tc><w:p>` + wrun("", "11") + `</w:p></w:tc></w:tr>
			<w:tr><w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p>` + wrun("", "Total") + `</w:p></w:tc></w:tr>
		</w:tbl>`
	res := conv(t, "report.docx", docxOf(t, body))
	if res.Title != "Quarterly Report" {
		t.Errorf("title = %q", res.Title)
	}
	wantMarkdown(t, res.Markdown, `
# Results

Revenue grew **twelve percent**, see [the appendix](<https://example.com/a b>) *now*.

## Details

- first bullet
    - nested bullet
1. step one
    1. sub a
    2. sub b
2. step two
    1. sub a again

| Region | Q1\|Q2 |
| --- | --- |
| North | 10<br>12 |
|  | 11 |
| Total |  |
`)
}

func conv(t *testing.T, name string, data []byte) Result {
	t.Helper()
	return convWith(t, name, "", data)
}

func pptxOf(t *testing.T, slides ...string) []byte {
	t.Helper()
	parts := map[string]string{
		"_rels/.rels":       rels(relEntry("rId1", "officeDocument", "ppt/presentation.xml")),
		"docProps/core.xml": core("Deck"),
	}
	var ids, relsList []string
	for i, s := range slides {
		n := string(rune('1' + i))
		// Slides are listed out of file order, so order must come from the list.
		file := "slides/slide" + string(rune('9'-i)) + ".xml"
		ids = append(ids, `<p:sldId id="25`+n+`" r:id="rS`+n+`"/>`)
		relsList = append(relsList, relEntry("rS"+n, "slide", file))
		parts["ppt/"+file] = `<?xml version="1.0"?><p:sld ` + nsP + `><p:cSld><p:spTree>` + s + `</p:spTree></p:cSld></p:sld>`
	}
	parts["ppt/presentation.xml"] = `<?xml version="1.0"?><p:presentation ` + nsP + `><p:sldIdLst>` + strings.Join(ids, "") + `</p:sldIdLst></p:presentation>`
	parts["ppt/_rels/presentation.xml.rels"] = rels(relsList...)
	return zipOf(t, parts)
}

func shape(ph string, y int, paras ...string) string {
	nv := `<p:nvSpPr><p:cNvPr id="1" name="s"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>`
	if ph != "" {
		nv = `<p:nvSpPr><p:cNvPr id="1" name="s"/><p:cNvSpPr/><p:nvPr><p:ph type="` + ph + `"/></p:nvPr></p:nvSpPr>`
	}
	var ps string
	for _, p := range paras {
		ps += `<a:p><a:r><a:t>` + p + `</a:t></a:r></a:p>`
	}
	return `<p:sp>` + nv + `<p:spPr><a:xfrm><a:off x="0" y="` + strconv.Itoa(y) + `"/></a:xfrm></p:spPr><p:txBody>` + ps + `</p:txBody></p:sp>`
}

func TestPPTX(t *testing.T) {
	slide1 := shape("", 500, "Body below the title", "second line") + shape("title", 100, "Welcome")
	slide2 := shape("title", 0, "Numbers") +
		`<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="2" name="t"/><p:cNvGraphicFramePr/><p:nvPr/></p:nvGraphicFramePr>
			<p:xfrm><a:off x="0" y="200"/></p:xfrm><a:graphic><a:graphicData><a:tbl>
			<a:tr><a:tc><a:txBody><a:p><a:r><a:t>k</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>v</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
			<a:tr><a:tc><a:txBody><a:p><a:r><a:t>a</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:rPr b="1"/><a:t>1</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
			</a:tbl></a:graphicData></a:graphic></p:graphicFrame>` +
		`<p:pic><p:nvPicPr><p:cNvPr id="3" name="Picture 3" descr="A cat"/><p:cNvPicPr/><p:nvPr/></p:nvPicPr><p:blipFill><a:blip r:embed="rImg"/></p:blipFill><p:spPr><a:xfrm><a:off x="0" y="900"/></a:xfrm></p:spPr></p:pic>`
	data := pptxOf(t, slide1, slide2)
	// Give slide 2 an image relationship and speaker notes.
	data = addParts(t, data, map[string]string{
		"ppt/slides/_rels/slide8.xml.rels": rels(relEntry("rImg", "image", "../media/image1.png"), relEntry("rN", "notesSlide", "../notesSlides/notesSlide1.xml")),
		"ppt/notesSlides/notesSlide1.xml": `<?xml version="1.0"?><p:notes ` + nsP + `><p:cSld><p:spTree>` +
			shape("sldImg", 0) + shape("body", 0, "Say the numbers slowly") + shape("sldNum", 0, "2") + `</p:spTree></p:cSld></p:notes>`,
	})
	res := conv(t, "deck.pptx", data)
	wantMarkdown(t, res.Markdown, `
<!-- Slide number: 1 -->
# Welcome

Body below the title
second line

<!-- Slide number: 2 -->
# Numbers

| k | v |
| --- | --- |
| a | **1** |

![A cat](image1.png)

### Notes:
Say the numbers slowly
`)
}

// addParts rebuilds an archive with extra parts.
func addParts(t *testing.T, data []byte, extra map[string]string) []byte {
	t.Helper()
	p, err := openPkg(Input{Reader: bytes.NewReader(data), Size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for name := range p.files {
		b, err := p.read(name)
		if err != nil {
			t.Fatal(err)
		}
		parts[name] = string(b)
	}
	for k, v := range extra {
		parts[k] = v
	}
	return zipOf(t, parts)
}

// Number formats show what kind of number a value is, without rounding
// it: a percentage, an amount and its currency, or a date.
func TestNumFmt(t *testing.T) {
	for _, tc := range []struct {
		code string
		v    float64
		want string
	}{
		{"General", 1234.5, "1234.5"},
		{"0%", 0.15, "15%"},
		{"0.00%", 0.123456, "12.3456%"},
		{"[Red]0.0%;[Blue]-0.0%", -0.5, "-50%"},
		{`0.0"%"`, 15, "15"}, // a quoted % is text, not a percentage
		{`"$"#,##0.00`, 1234.5, "$1234.5"},
		{`$#,##0.00_);($#,##0.00)`, -1234.5, "-$1234.5"},
		{`_($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)`, 99.999, "$99.999"},
		{`#,##0.00 [$€-407]`, 1234.5, "1234.5 €"},
		{`[$€-2] #,##0.00`, 1234.5, "€1234.5"},
		{`_-* #,##0.00\ [$€-407]_-`, 7, "7 €"},
		{`"£"#,##0`, 12, "£12"},
		{`[$USD] #,##0`, 1234, "USD 1234"},
		{`#,##0\ \€`, 12, "12 €"},
		{`#,##0.00 "days"`, 3, "3"},
		{`[$-409]mmmm d, yyyy`, 45292, "2024-01-01"},
		{`yyyy\-mm\-dd`, 45292, "2024-01-01"},
	} {
		if got := parseNumFmt(tc.code).format(tc.v, false); got != tc.want {
			t.Errorf("%s of %v: got %q, want %q (%+v)", tc.code, tc.v, got, tc.want, parseNumFmt(tc.code))
		}
	}
	if got := builtinNumFmt(10).format(0.0525, false); got != "5.25%" {
		t.Errorf("built-in 0.00%%: %q", got)
	}
}

// Cells can all name one long shared string, so a small workbook can ask
// for gigabytes of Markdown (POI's poc-shared-strings.xlsx). Tables and
// workbooks stop at maxMarkdown, saying what they leave out.
func TestSharedStringBomb(t *testing.T) {
	defer func(n int) { maxMarkdown = n }(maxMarkdown)
	maxMarkdown = 1 << 20
	long := strings.Repeat("x", 100<<10) // 100 KB, named by 30 cells: 3 MB
	var rows strings.Builder
	for r := 1; r <= 30; r++ {
		fmt.Fprintf(&rows, `<row r="%d"><c r="A%d" t="s"><v>0</v></c></row>`, r, r)
	}
	sheet := `<?xml version="1.0"?><worksheet ` + nsS + `><sheetData>` + rows.String() + `</sheetData></worksheet>`
	data := zipOf(t, map[string]string{
		"_rels/.rels":     rels(relEntry("rId1", "officeDocument", "xl/workbook.xml")),
		"xl/workbook.xml": `<?xml version="1.0"?><workbook ` + nsS + `><sheets><sheet name="A" sheetId="1" r:id="r1"/><sheet name="B" sheetId="2" r:id="r2"/><sheet name="C" sheetId="3" r:id="r3"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": rels(relEntry("r1", "worksheet", "worksheets/sheet1.xml"), relEntry("r2", "worksheet", "worksheets/sheet1.xml"),
			relEntry("r3", "worksheet", "worksheets/sheet1.xml"), relEntry("r4", "sharedStrings", "sharedStrings.xml")),
		"xl/sharedStrings.xml":     `<?xml version="1.0"?><sst ` + nsS + `><si><t>` + long + `</t></si></sst>`,
		"xl/worksheets/sheet1.xml": sheet,
	})
	md := conv(t, "bomb.xlsx", data).Markdown
	if len(md) > 2*maxMarkdown+len(long)*2 {
		t.Errorf("%d bytes of Markdown, past the %d-byte bound", len(md), maxMarkdown)
	}
	for _, want := range []string{"more rows not shown: the table is over", "[2 more sheets not shown: the workbook is over"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestXLSX(t *testing.T) {
	data := zipOf(t, map[string]string{
		"_rels/.rels":                rels(relEntry("rId1", "officeDocument", "xl/workbook.xml")),
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook ` + nsS + `><sheets><sheet name="Sales" sheetId="1" r:id="r1"/><sheet name="Empty" sheetId="2" r:id="r2"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": rels(relEntry("r1", "worksheet", "worksheets/sheet1.xml"), relEntry("r2", "worksheet", "worksheets/sheet2.xml"), relEntry("r3", "sharedStrings", "sharedStrings.xml"), relEntry("r4", "styles", "styles.xml")),
		"xl/sharedStrings.xml":       `<?xml version="1.0"?><sst ` + nsS + `><si><t>Item</t></si><si><r><t>Pri</t></r><r><t>ce</t></r><rPh><t>x</t></rPh></si><si><t>Widget</t></si></sst>`,
		"xl/styles.xml": `<?xml version="1.0"?><styleSheet ` + nsS + `><numFmts><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd"/><numFmt numFmtId="165" formatCode="#,##0.00 &quot;days&quot;"/><numFmt numFmtId="166" formatCode="&quot;$&quot;#,##0.00"/></numFmts>
			<cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="9"/><xf numFmtId="166"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0"?><worksheet ` + nsS + `><sheetData>
			<row r="2"><c r="B2" t="s"><v>0</v></c><c r="C2" t="s"><v>1</v></c><c r="D2" t="inlineStr"><is><t>When</t></is></c><c r="E2" t="inlineStr"><is><t>Span</t></is></c></row>
			<row r="3"><c r="B3" t="s"><v>2</v></c><c r="C3"><v>0.30000000000000004</v></c><c r="D3" s="1"><v>45292</v></c><c r="E3" s="3"><v>3</v></c></row>
			<row r="5"><c r="B5" t="b"><v>1</v></c><c r="C5"><f>SUM(C3:C4)</f></c><c r="D5" s="2"><v>45292.5</v></c><c r="E5"><f>E3*2</f><v>6</v></c></row>
			<row r="6"><c r="B6" t="inlineStr"><is><t>Margin</t></is></c><c r="C6" s="4"><v>0.1234</v></c><c r="D6" s="5"><v>1234.5</v></c><c r="E6" s="5"><v>-0.333333333333333</v></c></row>
		</sheetData></worksheet>`,
		"xl/worksheets/sheet2.xml": `<?xml version="1.0"?><worksheet ` + nsS + `><sheetData/></worksheet>`,
	})
	res := conv(t, "book.xlsx", data)
	wantMarkdown(t, res.Markdown, `
## Sales

| Item | Price | When | Span |
| --- | --- | --- | --- |
| Widget | 0.3 | 2024-01-01 | 3 |
| TRUE | =SUM(C3:C4) | 2024-01-01 12:00:00 | 6 |
| Margin | 12.34% | $1234.5 | -$0.333333333333333 |

## Empty
`)
}

func TestEPUB(t *testing.T) {
	data := zipOf(t, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" xmlns:dc="http://purl.org/dc/elements/1.1/">
			<metadata><dc:title>A Book</dc:title><dc:creator>Ann</dc:creator><dc:creator>Bo</dc:creator></metadata>
			<manifest><item id="c2" href="text/ch%202.xhtml"/><item id="c1" href="text/ch1.xhtml"/></manifest>
			<spine><itemref idref="c1"/><itemref idref="c2"/></spine></package>`,
		"OEBPS/text/ch1.xhtml":  `<html xmlns="http://www.w3.org/1999/xhtml"><head><title>x</title></head><body><h1>One</h1><p>It <em>began</em>.</p></body></html>`,
		"OEBPS/text/ch 2.xhtml": `<html xmlns="http://www.w3.org/1999/xhtml"><body><h1>Two</h1><ul><li>a</li><li>b</li></ul></body></html>`,
	})
	// Without a name, the format must be sniffed from the archive.
	res := convWith(t, "", "", data)
	if res.MIME != mimeEPUB || res.Title != "A Book" {
		t.Errorf("mime %q title %q", res.MIME, res.Title)
	}
	wantMarkdown(t, res.Markdown, `
**Title:** A Book
**Authors:** Ann, Bo

# One

It *began*.

# Two

- a
- b
`)
}

func TestPDF(t *testing.T) {
	res := conv(t, "paper.pdf", pdfOf(t, "Paper", "Hello PDF\nSecond line", "", "Last page"))
	if res.Title != "Paper" {
		t.Errorf("title = %q", res.Title)
	}
	for _, want := range []string{"<!-- Page 1 -->\nHello PDF", "Second line", "<!-- Page 3 -->\nLast page"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("missing %q in:\n%s", want, res.Markdown)
		}
	}
}

func TestPDFWithoutText(t *testing.T) {
	data := pdfOf(t, "Scan", "")
	_, err := Convert(context.Background(), Input{Name: "scan.pdf", Reader: bytes.NewReader(data), Size: int64(len(data))})
	if !errors.Is(err, ErrNoText) {
		t.Fatalf("err = %v, want ErrNoText", err)
	}
}

func TestHTML(t *testing.T) {
	page := `<html><head><title> My   Page </title><style>p{}</style></head><body>
		<nav><a href="/x">Home</a></nav><h2>Intro</h2><p>Some <b>bold</b> and <del>gone</del>.</p><script>alert(1)</script>
		<table><tr><th>a</th><th>b</th></tr><tr><td>1</td><td>2</td></tr></table></body></html>`
	res := convWith(t, "page", "text/html; charset=utf-8", []byte(page))
	if res.Title != "My Page" {
		t.Errorf("title = %q", res.Title)
	}
	for _, want := range []string{"## Intro", "**bold**", "~~gone~~", "| a | b |", "[Home](/x)"} {
		if !strings.Contains(res.Markdown, want) {
			t.Errorf("missing %q in:\n%s", want, res.Markdown)
		}
	}
	if strings.Contains(res.Markdown, "alert") || strings.Contains(res.Markdown, "My Page") {
		t.Errorf("head or script leaked into body:\n%s", res.Markdown)
	}
}

func TestHTMLCharset(t *testing.T) {
	page := []byte("<html><head><meta charset=\"iso-8859-1\"></head><body><p>caf\xe9</p></body></html>")
	res := convWith(t, "page.html", "", page)
	wantMarkdown(t, res.Markdown, "café")
}

func TestCSV(t *testing.T) {
	res := conv(t, "data.csv", []byte("\xef\xbb\xbfname,note\nann,\"a, b\"\nbo,x|y,extra\n"))
	wantMarkdown(t, res.Markdown, `
| name | note |  |
| --- | --- | --- |
| ann | a, b |  |
| bo | x\|y | extra |
`)
	res = conv(t, "data.tsv", []byte("a\tb\n1\t2\n"))
	wantMarkdown(t, res.Markdown, "| a | b |\n| --- | --- |\n| 1 | 2 |")
}

func TestText(t *testing.T) {
	res := convWith(t, "", "", []byte(`{"a": 1}`))
	if res.MIME != mimeJSON {
		t.Errorf("mime = %q", res.MIME)
	}
	wantMarkdown(t, res.Markdown, `{"a": 1}`)
	wantMarkdown(t, conv(t, "notes.md", []byte("# Hi\n")).Markdown, "# Hi")
}

func TestUnsupported(t *testing.T) {
	for name, data := range map[string][]byte{
		"blob":    {0, 1, 2, 3, 0xff, 0xfe},
		"bin.txt": {'h', 0, 'i', 0, 0, 0x89},
	} {
		_, err := Convert(context.Background(), Input{Name: name, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", name, err)
		}
	}
}

func TestMalformedDoesNotPanic(t *testing.T) {
	for _, name := range []string{"x.pdf", "x.docx", "x.pptx", "x.xlsx", "x.epub"} {
		data := []byte("PK\x03\x04 not really an archive %PDF-1.4")
		_, err := Convert(context.Background(), Input{Name: name, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if err == nil {
			t.Errorf("%s: converted garbage without error", name)
		}
	}
}

func TestDetect(t *testing.T) {
	docx := docxOf(t, para("", wrun("", "x")))
	for _, tc := range []struct {
		name, mime string
		data       []byte
		want       string
	}{
		{"a.DOCX", "", nil, mimeDOCX},
		{"https://x.test/r.pdf?dl=1", "", nil, mimePDF},
		{"download", "application/octet-stream", docx, mimeDOCX},
		{"download", "", []byte("%PDF-1.7\n"), mimePDF},
		{"page", "text/html; charset=utf-8", nil, mimeHTML},
		{"x.bin", "", []byte("<!DOCTYPE html><html><body>hi"), mimeHTML},
	} {
		in := Input{Name: tc.name, MIME: tc.mime, Reader: bytes.NewReader(tc.data), Size: int64(len(tc.data))}
		if got := Detect(in); got != tc.want {
			t.Errorf("Detect(%q, %q) = %q, want %q", tc.name, tc.mime, got, tc.want)
		}
	}
}

func TestPDFLigatures(t *testing.T) {
	data, err := os.ReadFile("../pdf/testdata/pdfminer/contrib/issue-1061-colour-space-stack.pdf")
	if err != nil {
		t.Fatal(err)
	}
	md := conv(t, "paper.pdf", data).Markdown
	if strings.ContainsAny(md, "ﬀﬁﬂﬃﬄﬅﬆ") {
		t.Error("ligature characters left in the Markdown")
	}
	if !strings.Contains(md, "Individual Differential Privacy") {
		t.Errorf("ﬀ not spelled out:\n%.300s", md)
	}
	if got := ligatures.Replace("ﬀ ﬁ ﬂ ﬃ ﬄ ﬅ ﬆ"); got != "ff fi fl ffi ffl st st" {
		t.Errorf("ligatures = %q", got)
	}
}

func TestZIP(t *testing.T) {
	inner := zipOf(t, map[string]string{"deep.md": "# Deep"})
	data := zipOf(t, map[string]string{
		"notes.md":      "# Notes\n\nhello",
		"data/rows.csv": "a,b\n1,2\n",
		"blob.bin":      "\x00\x01\x02",
		"inner.zip":     string(inner),
		"__MACOSX/._x":  "junk",
	})
	md := conv(t, "bundle.zip", data).Markdown
	for _, want := range []string{
		"Content from the zip file `bundle.zip`:",
		"## File: notes.md\n\n# Notes\n\nhello",
		"## File: data/rows.csv\n\n| a | b |",
		"## File: inner.zip\n\nContent from the zip file `inner.zip`:\n\n## File: deep.md\n\n# Deep",
		"## Not converted\n\n- blob.bin",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in:\n%s", want, md)
		}
	}
	if strings.Contains(md, "MACOSX") {
		t.Error("macOS metadata converted")
	}
}

func TestLegacyCharsets(t *testing.T) {
	// "café" in Windows-1252, and Japanese in Shift_JIS, neither declared.
	if md := conv(t, "a.txt", []byte("caf\xe9 au lait")).Markdown; md != "café au lait\n" {
		t.Errorf("windows-1252: %q", md)
	}
	sjis := []byte("\x93\xfa\x96\x7b\x8c\xea\x82\xcc\x83\x65\x83\x4c\x83\x58\x83\x67")
	if md := conv(t, "j.txt", sjis).Markdown; md != "日本語のテキスト\n" {
		t.Errorf("shift_jis: %q", md)
	}
	// A declared charset wins.
	if md := convWith(t, "x", "text/plain; charset=iso-8859-7", []byte("\xe1\xe2\xe3")).Markdown; md != "αβγ\n" {
		t.Errorf("declared greek: %q", md)
	}
}

func TestNotebook(t *testing.T) {
	nb := `{"nbformat": 4, "nbformat_minor": 5,
	 "metadata": {"language_info": {"name": "julia"}},
	 "cells": [
	  {"cell_type": "markdown", "source": ["# Analysis\n", "Some *notes*."]},
	  {"cell_type": "code", "source": "println(1+1)", "outputs": [
	    {"output_type": "stream", "name": "stdout", "text": ["2\n"]},
	    {"output_type": "display_data", "data": {"image/png": "iVBOR..."}}]},
	  {"cell_type": "code", "source": "error()", "outputs": [
	    {"output_type": "error", "ename": "ErrorException", "evalue": "boom", "traceback": ["..."]}]}
	 ]}`
	res := conv(t, "a.ipynb", []byte(nb))
	if res.Title != "Analysis" {
		t.Errorf("title %q", res.Title)
	}
	wantMarkdown(t, res.Markdown, "# Analysis\nSome *notes*.\n\n```julia\nprintln(1+1)\n```\n\nOutput:\n\n```\n2\n[image]\n```\n\n```julia\nerror()\n```\n\nOutput:\n\n```\nErrorException: boom\n```")
	// Detected as a notebook even with a plain JSON name.
	if md := conv(t, "export.json", []byte(nb)).Markdown; !strings.HasPrefix(md, "# Analysis") {
		t.Errorf("notebook named .json not detected:\n%s", md)
	}
}

func TestFeeds(t *testing.T) {
	atom := `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Dev Blog</title>
	 <entry><title>Release 2</title><link rel="alternate" href="https://x.test/r2"/><updated>2026-01-02</updated>
	  <author><name>Ann</name></author><content type="html">&lt;p&gt;Now with &lt;b&gt;more&lt;/b&gt;.&lt;/p&gt;</content></entry></feed>`
	wantMarkdown(t, conv(t, "feed.xml", []byte(atom)).Markdown,
		"# Dev Blog\n\n## Release 2\n\n**Link:** https://x.test/r2\n**Published:** 2026-01-02\n**Author:** Ann\n\nNow with **more**.")
	// Other XML passes through as text.
	if md := conv(t, "data.xml", []byte("<config><a>1</a></config>")).Markdown; md != "<config><a>1</a></config>\n" {
		t.Errorf("plain XML: %q", md)
	}
}

// TestXLS reads a BIFF8 workbook written by xlwt (testdata/gen/biff8.py)
// whose shared strings split across CONTINUE records, some inside 16-bit
// strings: every string must come back exactly.
func TestXLS(t *testing.T) {
	data, err := os.ReadFile("testdata/biff8.xls")
	if err != nil {
		t.Fatal(err)
	}
	md := conv(t, "biff8.xls", data).Markdown
	for i := range 600 {
		s := fmt.Sprintf("row-%04d-", i)
		if i%3 == 0 {
			s += "ελληνικά-日本語"
		} else {
			s += "latin-text-padding"
		}
		s += strings.Repeat("-", i%7)
		if want := fmt.Sprintf("| %s | %d |", s, i*3-100); !strings.Contains(md, want) {
			t.Fatalf("missing %q", want)
		}
	}
	for _, want := range []string{"| pi | 3.14159265358979 |", "| when | 2024-02-29 |", "| flag | TRUE |",
		"| big | 12345678.9 |", "## Second ✓\n\n| offset cell |"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestImagesAndMedia(t *testing.T) {
	for file, wants := range map[string][]string{
		"markitdown/test.jpg": {"# Image", "**Size:** 1615 × 1967 pixels (JPEG)",
			"**Title:** AutoGen: Enabling Next-Gen LLM Applications via Multi-Agent Conversation",
			"**Description:** AutoGen enables diverse LLM-based applications", "**Author:** AutoGen Authors",
			"**Created:** 2024-03-14 22:10:00"},
		"markitdown/test.mp3": {"# Audio", "**Title:** f67a499e-a7d0-4ca3-a49b-358bd934ae3e",
			"**Artist:** Artist Name Test String", "**Album:** Album Name Test String", "**Duration:** 6.",
			"**Sample rate:** 48000 Hz"},
		"markitdown/test.wav": {"**Format:** WAV", "**Duration:** 6.4 s", "**Channels:** 2", "**Bits per sample:** 16"},
		"markitdown/test.m4a": {"**Duration:** 6.4 s", "**Sample rate:** 48000 Hz"},
		"media.flac": {"**Title:** Fixture", "**Artist:** Docsight", "**Track:** 3/9", "**Format:** FLAC",
			"**Duration:** 0.5 s", "**Sample rate:** 8000 Hz"},
		"media.m4a": {"**Title:** Fixture", "**Album:** Tests", "**Genre:** Noise", "**Track:** 3/9", "**Date:** 2026"},
		"media.mp4": {"# Video", "**Title:** Fixture video", "**Size:** 64 × 48 pixels"},
	} {
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		md := conv(t, filepath.Base(file), data).Markdown
		for _, w := range wants {
			if !strings.Contains(md, w) {
				t.Errorf("%s: missing %q in:\n%s", file, w, md)
			}
		}
	}
}

func TestYouTube(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Fallback"></head><body><p>visible</p><script>
var ytInitialPlayerResponse = {"videoDetails":{"title":"How PDFs Work","author":"Doc Channel","lengthSeconds":"754",
"viewCount":"12345","shortDescription":"Line one.\nLine two.","keywords":["pdf","parsing"]},
"microformat":{"playerMicroformatRenderer":{"publishDate":"2026-01-05"}}};var other = 1;</script></body></html>`
	res := convWith(t, "https://www.youtube.com/watch?v=abc123", "text/html", []byte(page))
	wantMarkdown(t, res.Markdown, "# How PDFs Work\n\n**Channel:** Doc Channel\n**Duration:** 12:34\n**Views:** 12345\n"+
		"**Published:** 2026-01-05\n**Keywords:** pdf, parsing\n**URL:** https://www.youtube.com/watch?v=abc123\n\n## Description\n\nLine one.\nLine two.")
	// The same page from elsewhere is just a page.
	if md := convWith(t, "https://example.com/watch", "text/html", []byte(page)).Markdown; strings.Contains(md, "**Channel:**") {
		t.Error("non-YouTube URL treated as YouTube")
	}
}

func TestPDFPasswords(t *testing.T) {
	data, err := os.ReadFile("../pdf/testdata/pdfminer/encryption/aes-256-r6.pdf")
	if err != nil {
		t.Fatal(err)
	}
	try := func(pw string) (Result, error) {
		return Convert(context.Background(), Input{Name: "x.pdf", Password: pw, Reader: bytes.NewReader(data), Size: int64(len(data))})
	}
	if _, err := try(""); !errors.Is(err, ErrPasswordRequired) {
		t.Errorf("no password: %v, want ErrPasswordRequired", err)
	}
	if _, err := try("guess"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong password: %v, want ErrWrongPassword", err)
	}
	for _, pw := range []string{"usersecret", "ownersecret"} { // user or owner password
		if res, err := try(pw); err != nil || !strings.Contains(res.Markdown, "Hello World") {
			t.Errorf("%s: %v %q", pw, err, res.Markdown)
		}
	}
	// A PDF that only restricts permissions opens without one.
	open, _ := os.ReadFile("../pdf/testdata/pdfminer/encryption/encrypted_doc_no_id.pdf")
	if _, err := Convert(context.Background(), Input{Name: "y.pdf", Reader: bytes.NewReader(open), Size: int64(len(open))}); errors.Is(err, ErrPasswordRequired) {
		t.Error("permissions-only PDF asked for a password")
	}
}
