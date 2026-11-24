package convert

import (
	"context"
	"strings"

	"golang.org/x/net/html"
)

// feedRoot names the root element of an RSS, Atom or RSS 1.0 (RDF) feed,
// or "" for other XML.
func feedRoot(b []byte) string {
	root, err := parseXML(b)
	if err != nil {
		return ""
	}
	for _, c := range root.kids() {
		switch c.name {
		case "rss", "feed", "RDF":
			return c.name
		}
	}
	return ""
}

// convertFeed renders a feed's title and description, then each entry as a
// section: its title, link, date and author, and its content as Markdown.
func convertFeed(ctx context.Context, in Input) (Result, error) {
	b, err := readAll(in)
	if err != nil {
		return Result{}, err
	}
	root, err := parseXML(b)
	if err != nil {
		return Result{}, err
	}
	var title, desc string
	var entries []*node
	for _, top := range root.kids() {
		switch top.name {
		case "rss", "RDF":
			ch := top.child("channel")
			title, desc = text(ch.child("title")), text(ch.child("description"))
			entries = ch.all("item")
			if len(entries) == 0 {
				entries = top.all("item") // RSS 1.0 puts items beside the channel
			}
		case "feed":
			title, desc = text(top.child("title")), text(top.child("subtitle"))
			entries = top.all("entry")
		}
	}
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+title)
	}
	if desc != "" {
		blocks = append(blocks, feedHTML(ctx, desc))
	}
	for _, e := range entries {
		var meta []string
		if l := entryLink(e); l != "" {
			meta = append(meta, "**Link:** "+l)
		}
		for _, d := range []string{"pubDate", "published", "updated", "date"} {
			if v := text(e.child(d)); v != "" {
				meta = append(meta, "**Published:** "+v)
				break
			}
		}
		author := text(e.child("creator"))
		if a := e.child("author"); a != nil {
			if n := text(a.child("name")); n != "" {
				author = n
			} else if author == "" {
				author = text(a)
			}
		}
		if author != "" {
			meta = append(meta, "**Author:** "+author)
		}
		block := "## " + strings.Join(strings.Fields(text(e.child("title"))), " ")
		if len(meta) > 0 {
			block += "\n\n" + strings.Join(meta, "\n")
		}
		// Full content when the feed has it, else the summary.
		body := text(e.child("encoded"))
		for _, k := range []string{"content", "description", "summary"} {
			if body != "" {
				break
			}
			body = text(e.child(k))
		}
		if body != "" {
			block += "\n\n" + feedHTML(ctx, body)
		}
		blocks = append(blocks, block)
	}
	return Result{Markdown: joinBlocks(blocks), Title: title}, nil
}

func text(n *node) string { return strings.TrimSpace(n.str()) }

func entryLink(e *node) string {
	if l := text(e.child("link")); l != "" {
		return l // RSS
	}
	for _, l := range e.kids() { // Atom: the alternate link
		if l.name == "link" && (l.attr("rel") == "" || l.attr("rel") == "alternate") {
			return l.attr("href")
		}
	}
	return ""
}

// feedHTML converts HTML carried in a feed's text to Markdown. Plain text
// passes through as it is.
func feedHTML(ctx context.Context, s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return s
	}
	md, err := htmlToMarkdown(ctx, doc)
	if err != nil {
		return s
	}
	return strings.TrimSpace(md)
}
