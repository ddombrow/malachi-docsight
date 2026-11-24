package convert

import (
	"bytes"
	"context"
	"io"
	"strings"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

func convertHTML(ctx context.Context, in Input) (Result, error) {
	// Decode to UTF-8 from whatever charset the page declares.
	r, err := charset.NewReader(io.NewSectionReader(in.Reader, 0, in.Size), in.MIME)
	if err != nil {
		return Result{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxText))
	if err != nil {
		return Result{}, err
	}
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return Result{}, err
	}
	if res, ok := youtubeVideo(doc, raw, in.Name); ok {
		return res, nil
	}
	if res, ok, err := bingResults(ctx, doc, in.Name); ok {
		return res, err
	}
	if res, ok, err := mediaWiki(ctx, doc); ok {
		return res, err
	}
	md, err := htmlToMarkdown(ctx, doc)
	if err != nil {
		return Result{}, err
	}
	return Result{Markdown: md, Title: htmlTitle(doc)}, nil
}

// elideDataURIs shortens images embedded as data: URIs to their media type,
// as markitdown does: kilobytes of base64 tell a model nothing.
func elideDataURIs(doc *html.Node) {
	for _, img := range findNodes(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "img" }) {
		for i, a := range img.Attr {
			if a.Key == "src" && strings.HasPrefix(strings.ToLower(a.Val), "data:") {
				head, _, _ := strings.Cut(a.Val, ",")
				img.Attr[i].Val = head + ",..."
			}
		}
	}
}

func htmlToMarkdown(ctx context.Context, doc *html.Node) (string, error) {
	elideDataURIs(doc)
	conv := converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		table.NewTablePlugin(),
		strikethrough.NewStrikethroughPlugin(),
	))
	// Only the body is content; <head> holds the title and metadata.
	if body := findElement(doc, "body"); body != nil {
		doc = body
	}
	b, err := conv.ConvertNode(doc, converter.WithContext(ctx))
	return string(b), err
}

func htmlTitle(doc *html.Node) string {
	t := findElement(doc, "title")
	if t == nil || t.FirstChild == nil {
		return ""
	}
	return strings.Join(strings.Fields(t.FirstChild.Data), " ")
}

func findElement(n *html.Node, tag string) *html.Node {
	if n.Type == html.ElementNode && n.Data == tag {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, tag); found != nil {
			return found
		}
	}
	return nil
}
