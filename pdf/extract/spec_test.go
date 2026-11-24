package extract

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/ddombrow/malachi-docsight/pdf"
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// onePage builds a one-page PDF drawing content with Helvetica as /F1.
func onePage(content string) []byte {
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

func chars(t *testing.T, content string) []*layout.Char {
	t.Helper()
	doc, err := pdf.OpenBytes(onePage(content), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(doc).Page(context.Background(), doc.Pages()[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	return flatChars(p.Items)
}

// TestDoubleQuoteMovesToNextLine pins a deliberate difference from
// pdfminer: the " operator sets spacing, moves to the next line (like T*)
// and shows text (ISO 32000-2 9.4.3). pdfminer skips the move.
func TestDoubleQuoteMovesToNextLine(t *testing.T) {
	cs := chars(t, `BT /F1 10 Tf 12 TL 100 700 Td (a) Tj 0 0 (b) " ET`)
	if len(cs) != 2 {
		t.Fatalf("%d chars", len(cs))
	}
	if cs[0].X0 != cs[1].X0 || cs[0].Y0-cs[1].Y0 != 12 {
		t.Errorf(`" drew b at (%.2f, %.2f), want one line (12pt) below a at (%.2f, %.2f)`,
			cs[1].X0, cs[1].Y0, cs[0].X0, cs[0].Y0)
	}
}

func TestTextPositioning(t *testing.T) {
	// Helvetica "A" is 667/1000 em; TJ numbers move left in thousandths.
	cs := chars(t, `BT /F1 10 Tf 2 0 0 2 50 60 Tm [(A) -1000 (A)] TJ ET`)
	if len(cs) != 2 {
		t.Fatalf("%d chars", len(cs))
	}
	want := 50 + 2*(6.67+10) // first A's advance, then 1000/1000 em, both scaled by Tm
	if d := cs[1].X0 - want; d > 0.01 || d < -0.01 {
		t.Errorf("second A at x=%.3f, want %.3f", cs[1].X0, want)
	}
	if cs[0].Size != 20 {
		t.Errorf("size %.2f, want 20 (10pt scaled by 2)", cs[0].Size)
	}
}

func TestFormCycleIsRefused(t *testing.T) {
	// A form that draws itself must not recurse forever.
	doc, err := pdf.OpenBytes(selfDrawingForm(), "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(doc).Page(context.Background(), doc.Pages()[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(flatChars(p.Items)); n != 1 {
		t.Errorf("%d chars, want the form's one char drawn once", n)
	}
}

func selfDrawingForm() []byte {
	form := `BT /F1 10 Tf 10 10 Td (x) Tj ET /X1 Do`
	page := `/X1 Do`
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /Resources << /XObject << /X1 6 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(page), page),
		fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 100 100] /Resources << /Font << /F1 4 0 R >> /XObject << /X1 6 0 R >> >> /Length %d >>\nstream\n%s\nendstream", len(form), form),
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

func paths(t *testing.T, data []byte) []*layout.Path {
	t.Helper()
	doc, err := pdf.OpenBytes(data, "")
	if err != nil {
		t.Fatal(err)
	}
	ex := New(doc)
	ex.Paths = true
	p, err := ex.Page(context.Background(), doc.Pages()[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	var out []*layout.Path
	var walk func([]layout.Item)
	walk = func(items []layout.Item) {
		for _, it := range items {
			switch v := it.(type) {
			case *layout.Path:
				out = append(out, v)
			case *layout.Figure:
				walk(v.Items)
			}
		}
	}
	walk(p.Items)
	return out
}

// TestFObsoleteFill pins a difference from pdfminer, whose do_F does
// nothing: F fills a path exactly as f does (ISO 32000-2 8.5.3.1).
func TestFObsoleteFill(t *testing.T) {
	ps := paths(t, onePage("10 10 20 20 re F 50 50 m 60 50 l S"))
	if len(ps) != 2 || ps[0].Kind != layout.PathRect || !ps[0].Fill || ps[1].Kind != layout.PathLine {
		t.Fatalf("paths: %+v", ps)
	}
}

// TestFormMatrixDoesNotLeak pins a difference from pdfminer, which keeps a
// form's cm on its device after the form: Do draws a form inside an
// implicit q/Q, so what follows uses the page's matrix.
func TestFormMatrixDoesNotLeak(t *testing.T) {
	form := "1 0 0 1 100 100 cm 0 0 10 10 re f"
	page := "/X1 Do 10 10 40 40 re f"
	ps := paths(t, pageWithForm(page, form))
	if len(ps) != 2 {
		t.Fatalf("%d paths", len(ps))
	}
	if ps[0].X0 != 100 || ps[1].X0 != 10 || ps[1].Y0 != 10 {
		t.Errorf("form rect at %.0f, page rect at (%.0f, %.0f); want 100 and (10, 10)", ps[0].X0, ps[1].X0, ps[1].Y0)
	}
}

func TestPathShapes(t *testing.T) {
	ps := paths(t, onePage("0 0 m 100 0 l S 0 0 100 50 re S 0 0 m 50 50 l 100 0 l h f 0 0 m 10 0 l 15 0 20 5 20 10 c S"))
	kinds := []layout.PathKind{layout.PathLine, layout.PathRect, layout.PathCurve, layout.PathCurve}
	if len(ps) != len(kinds) {
		t.Fatalf("%d paths", len(ps))
	}
	for i, k := range kinds {
		if ps[i].Kind != k {
			t.Errorf("path %d: kind %d, want %d", i, ps[i].Kind, k)
		}
	}
}

// pageWithForm builds a one-page PDF whose page draws content and has a
// form XObject /X1 drawing form.
func pageWithForm(content, form string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /XObject << /X1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		fmt.Sprintf("<< /Type /XObject /Subtype /Form /BBox [0 0 200 200] /Length %d >>\nstream\n%s\nendstream", len(form), form),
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
