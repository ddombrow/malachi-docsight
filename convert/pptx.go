package convert

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
)

func convertPPTX(ctx context.Context, in Input) (Result, error) {
	p, err := openPkg(in)
	if err != nil {
		return Result{}, err
	}
	main := mainPart(p, "ppt/presentation.xml")
	pres, err := p.xml(main)
	if err != nil {
		return Result{}, err
	}
	if pres == nil {
		return Result{}, fmt.Errorf("pptx: missing %s", main)
	}
	rels, err := p.rels(main)
	if err != nil {
		return Result{}, err
	}
	var out []string
	for i, id := range pres.all("sldId") {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		r, ok := rels[id.rid()]
		if !ok {
			continue
		}
		md, err := pptxSlide(p, r.target)
		if err != nil {
			return Result{}, err
		}
		out = append(out, fmt.Sprintf("<!-- Slide number: %d -->\n%s", i+1, md))
	}
	return Result{Markdown: strings.Join(out, "\n\n"), Title: coreTitle(p)}, nil
}

type slide struct {
	p    *pkg
	rels map[string]rel
}

func pptxSlide(p *pkg, part string) (string, error) {
	root, err := p.xml(part)
	if err != nil || root == nil {
		return "", err
	}
	rels, err := p.rels(part)
	if err != nil {
		return "", err
	}
	s := &slide{p: p, rels: rels}
	blocks := s.shapes(root.path("sld", "cSld", "spTree"))
	for _, r := range rels {
		if r.typ != "notesSlide" {
			continue
		}
		if notes := s.notes(r.target); notes != "" {
			blocks = append(blocks, "### Notes:\n"+notes)
		}
	}
	return joinBlocks(blocks), nil
}

type placed struct {
	x, y int64
	md   string
}

// shapes renders a shape tree in reading order: top to bottom, then left to
// right, which is what a viewer sees rather than the order shapes were added.
func (s *slide) shapes(tree *node) []string {
	var items []placed
	for _, c := range tree.kids() {
		var md string
		var xfrm *node
		switch c.name {
		case "sp":
			md = s.textShape(c)
			xfrm = c.path("spPr", "xfrm")
		case "pic":
			md = s.picture(c)
			xfrm = c.path("spPr", "xfrm")
		case "graphicFrame":
			md = s.graphicFrame(c)
			xfrm = c.child("xfrm")
		case "grpSp":
			md = joinBlocks(s.shapes(c))
			xfrm = c.path("grpSpPr", "xfrm")
		default:
			continue
		}
		off := xfrm.child("off")
		x, _ := strconv.ParseInt(off.attr("x"), 10, 64)
		y, _ := strconv.ParseInt(off.attr("y"), 10, 64)
		items = append(items, placed{x: x, y: y, md: md})
	}
	slices.SortStableFunc(items, func(a, b placed) int {
		if a.y != b.y {
			return cmpInt(a.y, b.y)
		}
		return cmpInt(a.x, b.x)
	})
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.md)
	}
	return out
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func placeholder(sp *node) string {
	for _, nv := range []string{"nvSpPr", "nvPicPr", "nvGraphicFramePr"} {
		if ph := sp.path(nv, "nvPr", "ph"); ph != nil {
			if t := ph.attr("type"); t != "" {
				return t
			}
			return "body"
		}
	}
	return ""
}

func (s *slide) textShape(sp *node) string {
	text := s.textBody(sp.child("txBody"))
	if text == "" {
		return ""
	}
	switch placeholder(sp) {
	case "sldNum", "dt", "ftr", "hdr":
		return ""
	case "title", "ctrTitle":
		return "# " + strings.Join(strings.Fields(text), " ")
	}
	return text
}

// textBody renders DrawingML paragraphs, one per line.
func (s *slide) textBody(body *node) string {
	var lines []string
	for _, p := range body.kids() {
		if p.name != "p" {
			continue
		}
		var spans []span
		for _, r := range p.kids() {
			switch r.name {
			case "r", "fld":
				rpr := r.child("rPr")
				sp := span{text: r.child("t").str()}
				sp.bold = rpr.attr("b") == "1" || rpr.attr("b") == "true"
				sp.italic = rpr.attr("i") == "1" || rpr.attr("i") == "true"
				sp.strike = rpr.attr("strike") != "" && rpr.attr("strike") != "noStrike"
				if h := rpr.child("hlinkClick"); h != nil {
					if rel, ok := s.rels[h.rid()]; ok && rel.external {
						sp.link = rel.target
					}
				}
				spans = append(spans, sp)
			case "br":
				spans = append(spans, span{text: "\n"})
			}
		}
		if line := strings.TrimSpace(inline(spans)); line != "" {
			if p.child("pPr").child("buChar") != nil || p.child("pPr").child("buAutoNum") != nil {
				line = "- " + line
			}
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func (s *slide) picture(pic *node) string {
	nv := pic.path("nvPicPr", "cNvPr")
	alt := strings.TrimSpace(nv.attr("descr"))
	if alt == "" {
		alt = strings.TrimSpace(nv.attr("title"))
	}
	if alt == "" {
		alt = nv.attr("name")
	}
	target := ""
	if blip := pic.all("blip"); len(blip) > 0 {
		if r, ok := s.rels[blip[0].attr("embed")]; ok {
			target = path.Base(r.target)
		}
	}
	alt = strings.ReplaceAll(strings.Join(strings.Fields(alt), " "), "]", `\]`)
	return "![" + alt + "](" + linkTarget(target) + ")"
}

func (s *slide) graphicFrame(gf *node) string {
	data := gf.path("graphic", "graphicData")
	if tbl := data.child("tbl"); tbl != nil {
		var rows [][]string
		for _, tr := range tbl.kids() {
			if tr.name != "tr" {
				continue
			}
			var row []string
			for _, tc := range tr.kids() {
				if tc.name != "tc" {
					continue
				}
				if tc.attr("hMerge") == "1" || tc.attr("vMerge") == "1" {
					row = append(row, "")
					continue
				}
				row = append(row, s.textBody(tc.child("txBody")))
			}
			rows = append(rows, row)
		}
		return mdTable(rows)
	}
	if c := data.child("chart"); c != nil {
		if r, ok := s.rels[c.rid()]; ok {
			return s.chart(r.target)
		}
	}
	return ""
}

// chart renders a chart's title and data as a table: categories down the
// side, one column per series.
func (s *slide) chart(part string) string {
	root, err := s.p.xml(part)
	if err != nil || root == nil {
		return ""
	}
	chart := root.path("chartSpace", "chart")
	md := "### Chart"
	if t := strings.TrimSpace(chart.child("title").textOf("t")); t != "" {
		md += ": " + t
	}
	series := chart.all("ser")
	if len(series) == 0 {
		return md
	}
	header := []string{"Category"}
	var cats []string
	cols := make([]map[int]string, len(series))
	for i, ser := range series {
		header = append(header, strings.TrimSpace(ser.child("tx").textOf("v")))
		if cats == nil {
			cats = chartPoints(ser.child("cat"))
		}
		cols[i] = map[int]string{}
		for j, v := range chartPoints(ser.child("val")) {
			cols[i][j] = v
		}
	}
	rows := [][]string{header}
	for j, c := range cats {
		row := []string{c}
		for i := range series {
			row = append(row, cols[i][j])
		}
		rows = append(rows, row)
	}
	return md + "\n\n" + mdTable(rows)
}

// chartPoints reads a chart data reference's cached values in index order.
func chartPoints(ref *node) []string {
	var out []string
	for _, pt := range ref.all("pt") {
		idx, err := strconv.Atoi(pt.attr("idx"))
		if err != nil || idx > 1<<16 {
			continue
		}
		for len(out) <= idx {
			out = append(out, "")
		}
		out[idx] = strings.TrimSpace(pt.child("v").str())
	}
	return out
}

func (s *slide) notes(part string) string {
	root, err := s.p.xml(part)
	if err != nil || root == nil {
		return ""
	}
	var parts []string
	for _, sp := range root.all("sp") {
		if placeholder(sp) == "body" {
			if t := s.textBody(sp.child("txBody")); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}
