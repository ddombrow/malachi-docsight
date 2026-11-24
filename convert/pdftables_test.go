package convert

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

// gridPDF builds a one-page PDF: content drawn with Helvetica as /F1.
func gridPDF(content string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offs []int
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// grid draws a ruled grid at (x, top) with the given column widths and row
// height, and the text of each cell (lines separated by \n).
func grid(x, top float64, widths []float64, rowH float64, cells [][]string) string {
	var b strings.Builder
	total := 0.0
	for _, w := range widths {
		total += w
	}
	for r := 0; r <= len(cells); r++ {
		y := top - float64(r)*rowH
		fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", x, y, x+total, y)
	}
	cx := x
	for c := 0; c <= len(widths); c++ {
		fmt.Fprintf(&b, "%.1f %.1f m %.1f %.1f l S\n", cx, top, cx, top-float64(len(cells))*rowH)
		if c < len(widths) {
			cx += widths[c]
		}
	}
	for r, row := range cells {
		cx := x
		for c, text := range row {
			for k, line := range strings.Split(text, "\n") {
				fmt.Fprintf(&b, "BT /F1 9 Tf %.1f %.1f Td (%s) Tj ET\n", cx+3, top-float64(r)*rowH-11-float64(k)*11, line)
			}
			cx += widths[c]
		}
	}
	return b.String()
}

func textAt(x, y float64, s string) string {
	return fmt.Sprintf("BT /F1 11 Tf %.1f %.1f Td (%s) Tj ET\n", x, y, s)
}

func TestPDFRuledTable(t *testing.T) {
	content := textAt(72, 720, "Quarterly results are below.") +
		grid(72, 700, []float64{150, 80, 80}, 16, [][]string{
			{"Region", "Q1", "Q2"}, {"North", "10", "12"}, {"South", "7", "9"},
		}) +
		textAt(72, 600, "Figures are in thousands.")
	md := conv(t, "t.pdf", gridPDF(content)).Markdown
	want := "Quarterly results are below.\n\n| Region | Q1 | Q2 |\n| --- | --- | --- |\n| North | 10 | 12 |\n| South | 7 | 9 |\n\nFigures are in thousands."
	if !strings.Contains(md, want) {
		t.Errorf("got:\n%s\nwant it to contain:\n%s", md, want)
	}
	if strings.Count(md, "North") != 1 {
		t.Error("table text also laid out as paragraphs")
	}
}

func TestPDFBandedRows(t *testing.T) {
	// Rules every three rows, as forms often draw them.
	content := grid(72, 700, []float64{120, 60}, 36, [][]string{
		{"State", "Count"}, {"Alabama\nAlaska\nArizona", "18,870\n209\n2,303"}, {"Ohio\nOregon\nUtah", "9,338\n35\n10,429"},
	})
	md := conv(t, "t.pdf", gridPDF(content)).Markdown
	for _, row := range []string{"| Alabama | 18,870 |", "| Alaska | 209 |", "| Arizona | 2,303 |", "| Utah | 10,429 |"} {
		if !strings.Contains(md, row) {
			t.Errorf("missing %q in:\n%s", row, md)
		}
	}
}

func TestPDFGridsThatAreNotTables(t *testing.T) {
	for name, content := range map[string]string{
		// A frame of rows around paragraphs: one column.
		"one column": grid(72, 700, []float64{400}, 16, [][]string{{"First boxed note"}, {"Second boxed note"}, {"Third"}}),
		// Prose in cells: a layout of text boxes, not data.
		"prose": grid(72, 700, []float64{250, 250}, 40, [][]string{
			{"The committee met on Tuesday to review\nthe proposal and agreed to circulate a\nrevised draft before the next meeting.",
				"Members raised concerns about the cost\nof the second phase and asked for more\ndetail on how it would be financed."},
			{"A vote on the final version is expected\nonce the revised draft has been read by\nall members of the committee in full.",
				"The chair thanked the working group for\ntheir efforts over the past few months\nand closed the meeting at half past four."},
		}),
	} {
		md := conv(t, "t.pdf", gridPDF(content)).Markdown
		if strings.Contains(md, "| --- |") {
			t.Errorf("%s: rendered as a table:\n%s", name, md)
		}
	}
}

// TestPDFTablesFromSamples checks ruled tables in committed pdfminer
// samples: an Excel export and a Polish VAT invoice.
func TestPDFTablesFromSamples(t *testing.T) {
	for file, want := range map[string]string{
		"contrib/issue-00369-excel.pdf":       "| 1 | 2 | 3 |\n| --- | --- | --- |\n| 4 | 5 | 6 |\n| 7 | 8 | 9 |",
		"contrib/issue-625-identity-cmap.pdf": "| Stawka VAT | Wartość netto | Kwota VAT | Wartość brutto |\n| --- | --- | --- | --- |\n| 23% | 121,00 | 27,83 | 148,83 |\n| Razem | 121,00 | 27,83 | 148,83 |",
	} {
		data, err := os.ReadFile("../pdf/testdata/pdfminer/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if md := conv(t, "x.pdf", data).Markdown; !strings.Contains(md, want) {
			t.Errorf("%s: missing table:\n%s\nin:\n%s", file, want, md)
		}
	}
}
