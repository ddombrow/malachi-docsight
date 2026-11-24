package convert

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
)

// convertEPUB converts each chapter in reading order (the OPF spine) as HTML,
// under a header of the book's metadata.
func convertEPUB(ctx context.Context, in Input) (Result, error) {
	p, err := openPkg(in)
	if err != nil {
		return Result{}, err
	}
	container, err := p.xml("META-INF/container.xml")
	if err != nil {
		return Result{}, err
	}
	var opfPath string
	if rf := container.all("rootfile"); len(rf) > 0 {
		opfPath = rf[0].attr("full-path")
	}
	if opfPath == "" {
		return Result{}, fmt.Errorf("epub: no package document in META-INF/container.xml")
	}
	opf, err := p.xml(opfPath)
	if err != nil {
		return Result{}, err
	}
	if opf == nil {
		return Result{}, fmt.Errorf("epub: missing %s", opfPath)
	}
	dir := path.Dir(opfPath)
	manifest := map[string]string{}
	for _, item := range opf.all("item") {
		href, err := url.PathUnescape(item.attr("href"))
		if err != nil {
			href = item.attr("href")
		}
		manifest[item.attr("id")] = resolve(dir+"/", href)
	}

	meta := opf.path("package", "metadata")
	title := strings.TrimSpace(meta.textOf("title"))
	// The metadata block uses markitdown's labels, one per line.
	var fields []string
	for _, field := range []struct{ label, tag string }{
		{"Title", "title"}, {"Authors", "creator"}, {"Language", "language"},
		{"Publisher", "publisher"}, {"Date", "date"}, {"Description", "description"},
		{"Identifier", "identifier"},
	} {
		var vals []string
		for _, n := range meta.all(field.tag) {
			if v := strings.TrimSpace(n.str()); v != "" {
				vals = append(vals, v)
			}
		}
		if len(vals) > 0 {
			fields = append(fields, fmt.Sprintf("**%s:** %s", field.label, strings.Join(vals, ", ")))
		}
	}
	header := []string{strings.Join(fields, "\n")}
	blocks := header

	for _, ref := range opf.all("itemref") {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		part, ok := manifest[ref.attr("idref")]
		if !ok {
			continue
		}
		b, err := p.read(part)
		if err != nil {
			return Result{}, err
		}
		if b == nil {
			continue
		}
		doc, err := html.Parse(bytes.NewReader(b))
		if err != nil {
			return Result{}, fmt.Errorf("epub: %s: %w", part, err)
		}
		md, err := htmlToMarkdown(ctx, doc)
		if err != nil {
			return Result{}, fmt.Errorf("epub: %s: %w", part, err)
		}
		blocks = append(blocks, md)
	}
	return Result{Markdown: joinBlocks(blocks), Title: title}, nil
}
