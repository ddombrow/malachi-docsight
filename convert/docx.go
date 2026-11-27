package convert

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"
)

// docx holds what rendering a Word body needs from the rest of the package.
type docx struct {
	styles   map[string]docxStyle
	lists    map[string]map[int]bool // numId -> level -> ordered
	rels     map[string]rel
	counters map[string][]int // numId -> running number per level

	// Comments, footnotes and endnotes, by id, rendered as Markdown
	// footnotes in the order the body refers to them.
	notes map[string]map[string]*node // "comment", "footnote", "endnote" -> id -> element
	cited []string                    // the footnote definitions, in order
	seen  map[string]string           // kind+id -> footnote label
}

type docxStyle struct {
	heading int // 1-9, or 0 for body text
	basedOn string
	numID   string
	ilvl    int
}

func convertDOCX(ctx context.Context, in Input) (Result, error) {
	p, err := openPkg(in)
	if err != nil {
		return Result{}, err
	}
	main := mainPart(p, "word/document.xml")
	doc, err := p.xml(main)
	if err != nil {
		return Result{}, err
	}
	if doc == nil {
		return Result{}, fmt.Errorf("docx: missing %s", main)
	}
	d := &docx{counters: map[string][]int{}, notes: map[string]map[string]*node{}, seen: map[string]string{}}
	if d.styles, err = docxStyles(p); err != nil {
		return Result{}, err
	}
	if d.lists, err = docxNumbering(p); err != nil {
		return Result{}, err
	}
	if d.rels, err = p.rels(main); err != nil {
		return Result{}, err
	}
	for kind, part := range map[string]string{"comment": "word/comments.xml", "footnote": "word/footnotes.xml", "endnote": "word/endnotes.xml"} {
		root, _ := p.xml(part)
		d.notes[kind] = map[string]*node{}
		for _, n := range root.all(kind) {
			d.notes[kind][n.attr("id")] = n
		}
	}
	body := doc.path("document", "body")
	var blocks []docxBlock
	d.blocks(ctx, body, &blocks)
	md := joinDocx(blocks)
	if len(d.cited) > 0 {
		md += "\n\n" + strings.Join(d.cited, "\n")
	}
	return Result{Markdown: md, Title: coreTitle(p)}, ctx.Err()
}

type docxBlock struct {
	text string
	list bool
}

// joinDocx keeps consecutive list items together, one per line, and puts a
// blank line between everything else.
func joinDocx(blocks []docxBlock) string {
	var b strings.Builder
	prevList := false
	for _, blk := range blocks {
		if strings.TrimSpace(blk.text) == "" {
			continue
		}
		if b.Len() > 0 {
			if blk.list && prevList {
				b.WriteString("\n")
			} else {
				b.WriteString("\n\n")
			}
		}
		b.WriteString(blk.text)
		prevList = blk.list
	}
	return b.String()
}

// blocks renders the paragraphs and tables in a container, in order.
func (d *docx) blocks(ctx context.Context, n *node, out *[]docxBlock) {
	for _, c := range n.kids() {
		if ctx.Err() != nil {
			return
		}
		switch c.name {
		case "p":
			if blk, ok := d.paragraph(c); ok {
				*out = append(*out, blk)
			}
			d.textBoxes(ctx, c, out)
		case "tbl":
			*out = append(*out, docxBlock{text: strings.TrimRight(d.table(c), "\n")})
			d.textBoxes(ctx, c, out)
		case "sdt":
			d.blocks(ctx, c.child("sdtContent"), out)
		case "customXml", "ins", "smartTag":
			d.blocks(ctx, c, out)
		}
	}
}

// allOutsideFallback finds the named descendants of n, except in an
// mc:Fallback, which repeats its mc:Choice for older readers.
func allOutsideFallback(n *node, name string) []*node {
	var out []*node
	var walk func(*node)
	walk = func(m *node) {
		for _, c := range m.kids() {
			switch c.name {
			case "Fallback":
			case name:
				out = append(out, c)
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// textBoxes renders the text boxes drawn in a paragraph or table, after
// it. A drawing often comes twice, as DrawingML and as a VML fallback for
// older readers: the fallback is skipped, so each box is read once.
func (d *docx) textBoxes(ctx context.Context, n *node, out *[]docxBlock) {
	for _, c := range n.kids() {
		switch c.name {
		case "Fallback":
		case "txbxContent":
			d.blocks(ctx, c, out)
		default:
			d.textBoxes(ctx, c, out)
		}
	}
}

func (d *docx) paragraph(p *node) (docxBlock, bool) {
	ppr := p.child("pPr")
	styleID := ppr.child("pStyle").attr("val")
	heading := d.heading(styleID)
	if lvl := ppr.child("outlineLvl"); lvl != nil && heading == 0 {
		if n, err := strconv.Atoi(lvl.attr("val")); err == nil && n < 9 {
			heading = n + 1
		}
	}
	text := strings.TrimSpace(inline(d.spans(p, heading > 0)))
	if text == "" {
		return docxBlock{}, false
	}
	if heading > 0 {
		return docxBlock{text: strings.Repeat("#", min(heading, 6)) + " " + text}, true
	}
	numID, ilvl := d.numbering(ppr, styleID)
	if numID == "" {
		return docxBlock{text: text}, true
	}
	indent := strings.Repeat("    ", ilvl)
	if !d.lists[numID][ilvl] {
		return docxBlock{text: indent + "- " + text, list: true}, true
	}
	counts := d.counters[numID]
	for len(counts) <= ilvl {
		counts = append(counts, 0)
	}
	counts[ilvl]++
	for i := ilvl + 1; i < len(counts); i++ {
		counts[i] = 0 // a deeper list restarts after a shallower item
	}
	d.counters[numID] = counts
	return docxBlock{text: fmt.Sprintf("%s%d. %s", indent, counts[ilvl], text), list: true}, true
}

// numbering returns the list a paragraph belongs to, set on the paragraph
// itself or inherited from its style; numId 0 means explicitly none.
func (d *docx) numbering(ppr *node, styleID string) (string, int) {
	if np := ppr.child("numPr"); np != nil {
		id := np.child("numId").attr("val")
		lvl, _ := strconv.Atoi(np.child("ilvl").attr("val"))
		if id == "0" {
			return "", 0
		}
		if id != "" {
			return id, lvl
		}
	}
	for range 10 {
		s, ok := d.styles[styleID]
		if !ok {
			break
		}
		if s.numID != "" && s.numID != "0" {
			return s.numID, s.ilvl
		}
		styleID = s.basedOn
	}
	return "", 0
}

func (d *docx) heading(styleID string) int {
	for range 10 { // follow basedOn, bounded in case of a cycle
		s, ok := d.styles[styleID]
		if !ok {
			return 0
		}
		if s.heading > 0 {
			return s.heading
		}
		styleID = s.basedOn
	}
	return 0
}

// spans collects a paragraph's runs, descending into hyperlinks, tracked
// insertions and content controls. Deleted text is left out. Headings drop
// bold, which is how most templates style them anyway.
func (d *docx) spans(p *node, plain bool) []span {
	var out []span
	var walk func(n *node, link string)
	walk = func(n *node, link string) {
		for _, c := range n.kids() {
			switch c.name {
			case "r":
				out = append(out, d.run(c, link, plain))
				for _, img := range d.images(c) {
					out = append(out, span{text: img})
				}
				for _, ref := range c.kids() {
					kind, ok := map[string]string{"commentReference": "comment", "footnoteReference": "footnote",
						"endnoteReference": "endnote"}[ref.name]
					if ok {
						out = append(out, span{text: d.cite(kind, ref.attr("id"))})
					}
				}
			case "oMath":
				out = append(out, span{text: "$" + ommlLaTeX(c) + "$"})
			case "oMathPara":
				var eqs []string
				for _, m := range c.all("oMath") {
					eqs = append(eqs, ommlLaTeX(m))
				}
				out = append(out, span{text: "$$" + strings.Join(eqs, ` \\ `) + "$$"})
			case "hyperlink":
				target := ""
				if r, ok := d.rels[c.rid()]; ok && r.external {
					target = r.target
				}
				walk(c, target)
			case "ins", "smartTag", "fldSimple", "customXml":
				walk(c, link)
			case "sdt":
				walk(c.child("sdtContent"), link)
			}
		}
	}
	walk(p, "")
	return out
}

// cite returns the footnote label for a comment, footnote or endnote,
// recording its definition the first time it is cited.
func (d *docx) cite(kind, id string) string {
	if label, ok := d.seen[kind+id]; ok {
		return "[^" + label + "]"
	}
	n := d.notes[kind][id]
	if n == nil {
		return ""
	}
	label := map[string]string{"comment": "c", "footnote": "", "endnote": "e"}[kind] + fmt.Sprint(len(d.seen)+1)
	d.seen[kind+id] = label
	var paras []string
	for _, p := range n.all("p") {
		if t := strings.TrimSpace(inline(d.spans(p, false))); t != "" {
			paras = append(paras, t)
		}
	}
	text := strings.Join(paras, " ")
	if kind == "comment" {
		who := n.attr("author")
		if who == "" {
			who = "Comment"
		}
		text = "**" + who + ":** " + text
	}
	d.cited = append(d.cited, "[^"+label+"]: "+text)
	return "[^" + label + "]"
}

// images renders the pictures in a run, DrawingML or legacy VML, as
// Markdown images: their alt text, and the media file they show.
func (d *docx) images(r *node) []string {
	var out []string
	for _, dr := range allOutsideFallback(r, "drawing") {
		blips := dr.all("blip")
		if len(blips) == 0 {
			continue // a shape or text box, not a picture
		}
		alt := ""
		if pr := dr.all("docPr"); len(pr) > 0 {
			alt = pr[0].attr("descr")
			if alt == "" {
				alt = pr[0].attr("title")
			}
		}
		target := ""
		if rel, ok := d.rels[blips[0].attr("embed")]; ok {
			target = path.Base(rel.target)
		}
		out = append(out, mdImage(alt, target))
	}
	for _, im := range allOutsideFallback(r, "imagedata") {
		target := ""
		if rel, ok := d.rels[im.rid()]; ok {
			target = path.Base(rel.target)
		}
		out = append(out, mdImage(im.attr("title"), target))
	}
	return out
}

// mdImage renders a Markdown image, its alt text on one line.
func mdImage(alt, target string) string {
	alt = strings.ReplaceAll(strings.Join(strings.Fields(alt), " "), "]", `\]`)
	return "![" + alt + "](" + linkTarget(target) + ")"
}

func (d *docx) run(r *node, link string, plain bool) span {
	rpr := r.child("rPr")
	s := span{link: link}
	if !plain {
		s.bold = on(rpr.child("b"))
		s.italic = on(rpr.child("i"))
		s.strike = on(rpr.child("strike")) || on(rpr.child("dstrike"))
	}
	var b strings.Builder
	for _, c := range r.kids() {
		switch c.name {
		case "t":
			b.WriteString(c.str())
		case "tab", "ptab":
			b.WriteString("\t")
		case "br", "cr":
			b.WriteString("\n")
		case "noBreakHyphen":
			b.WriteString("-")
		}
	}
	s.text = b.String()
	if on(rpr.child("caps")) { // shown in capitals, whatever was typed
		s.text = strings.ToUpper(s.text)
	}
	return s
}

// on reads an OOXML toggle property: present means on unless its value
// says otherwise.
func on(n *node) bool {
	if n == nil {
		return false
	}
	switch n.attr("val") {
	case "0", "false", "off", "none":
		return false
	}
	return true
}

func (d *docx) table(tbl *node) string {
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
			tcpr := tc.child("tcPr")
			text := ""
			// A vertically merged cell repeats nothing below its first row.
			if vm := tcpr.child("vMerge"); vm == nil || vm.attr("val") == "restart" {
				text = d.cellText(tc)
			}
			row = append(row, text)
			if span, err := strconv.Atoi(tcpr.child("gridSpan").attr("val")); err == nil {
				for i := 1; i < span; i++ {
					row = append(row, "")
				}
			}
		}
		rows = append(rows, row)
	}
	return mdTable(rows)
}

func (d *docx) cellText(tc *node) string {
	var lines []string
	for _, p := range tc.all("p") {
		if t := strings.TrimSpace(inline(d.spans(p, false))); t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n")
}

func docxStyles(p *pkg) (map[string]docxStyle, error) {
	root, err := p.xml("word/styles.xml")
	out := map[string]docxStyle{}
	if err != nil || root == nil {
		return out, err
	}
	for _, s := range root.all("style") {
		if s.attr("type") != "paragraph" {
			continue
		}
		st := docxStyle{basedOn: s.child("basedOn").attr("val")}
		name := strings.ToLower(s.child("name").attr("val"))
		switch {
		case name == "title":
			st.heading = 1
		case strings.HasPrefix(name, "heading "):
			if n, err := strconv.Atoi(strings.TrimPrefix(name, "heading ")); err == nil {
				st.heading = n
			}
		}
		if st.heading == 0 {
			if lvl := s.path("pPr", "outlineLvl"); lvl != nil {
				if n, err := strconv.Atoi(lvl.attr("val")); err == nil && n < 9 {
					st.heading = n + 1
				}
			}
		}
		if np := s.path("pPr", "numPr"); np != nil {
			st.numID = np.child("numId").attr("val")
			st.ilvl, _ = strconv.Atoi(np.child("ilvl").attr("val"))
		}
		out[s.attr("styleId")] = st
	}
	return out, nil
}

// docxNumbering maps each list (numId) to whether each of its levels is
// numbered rather than bulleted.
func docxNumbering(p *pkg) (map[string]map[int]bool, error) {
	root, err := p.xml("word/numbering.xml")
	out := map[string]map[int]bool{}
	if err != nil || root == nil {
		return out, err
	}
	abstract := map[string]map[int]bool{}
	for _, a := range root.all("abstractNum") {
		levels := map[int]bool{}
		for _, l := range a.kids() {
			if l.name != "lvl" {
				continue
			}
			lvl, _ := strconv.Atoi(l.attr("ilvl"))
			f := l.child("numFmt").attr("val")
			levels[lvl] = f != "" && f != "bullet" && f != "none"
		}
		abstract[a.attr("abstractNumId")] = levels
	}
	for _, n := range root.all("num") {
		out[n.attr("numId")] = abstract[n.child("abstractNumId").attr("val")]
	}
	return out, nil
}

// mainPart finds an OOXML package's main document from its root
// relationships, falling back to the conventional name.
func mainPart(p *pkg, fallback string) string {
	rels, _ := p.rels("")
	for _, r := range rels {
		if r.typ == "officeDocument" && !r.external {
			return r.target
		}
	}
	return fallback
}

// coreTitle reads the title from an OOXML package's core properties.
func coreTitle(p *pkg) string {
	core, _ := p.xml("docProps/core.xml")
	return strings.TrimSpace(core.textOf("title"))
}
