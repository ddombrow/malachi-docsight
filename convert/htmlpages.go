package convert

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Some sites' pages are mostly navigation around the content an agent
// wants. These recognize a few and keep just the content.

// mediaWiki keeps a MediaWiki article (Wikipedia, Fandom, any wiki on the
// software): its title and the content area, without the sidebars, menus
// and language list around it. It is recognized by its markup, so it works
// for saved pages and any wiki's domain.
func mediaWiki(ctx context.Context, doc *html.Node) (Result, bool, error) {
	content := findNode(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && attr(n, "id") == "mw-content-text" })
	if content == nil {
		return Result{}, false, nil
	}
	title := ""
	if t := findNode(doc, func(n *html.Node) bool { return hasClass(n, "mw-page-title-main") }); t != nil {
		title = nodeText(t)
	} else if t := findNode(doc, func(n *html.Node) bool { return attr(n, "id") == "firstHeading" }); t != nil {
		title = nodeText(t)
	}
	title = strings.Join(strings.Fields(title), " ")
	// Section edit links read as "[edit]" noise in Markdown.
	removeNodes(content, func(n *html.Node) bool { return hasClass(n, "mw-editsection") })
	md, err := htmlToMarkdown(ctx, content)
	if err != nil {
		return Result{}, true, err
	}
	if title != "" {
		md = "# " + title + "\n\n" + md
	} else {
		title = htmlTitle(doc)
	}
	return Result{Markdown: md, Title: title}, true, nil
}

var bingSearch = regexp.MustCompile(`^https?://(www\.)?bing\.com/search\?`)

// bingResults keeps a Bing results page's results, with Bing's click-
// tracking redirects replaced by the pages they lead to.
func bingResults(ctx context.Context, doc *html.Node, pageURL string) (Result, bool, error) {
	if !bingSearch.MatchString(pageURL) {
		return Result{}, false, nil
	}
	u, err := url.Parse(pageURL)
	if err != nil {
		return Result{}, false, nil
	}
	query := u.Query().Get("q")
	var results []string
	for _, r := range findNodes(doc, func(n *html.Node) bool { return hasClass(n, "b_algo") }) {
		removeNodes(r, func(n *html.Node) bool { return hasClass(n, "algoSlug_icon") })
		for _, a := range findNodes(r, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			for i, at := range a.Attr {
				if at.Key == "href" {
					a.Attr[i].Val = bingTarget(at.Val)
				}
			}
		}
		md, err := htmlToMarkdown(ctx, r)
		if err != nil {
			return Result{}, true, err
		}
		var lines []string
		for _, l := range strings.Split(md, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				lines = append(lines, l)
			}
		}
		results = append(results, strings.Join(lines, "\n"))
	}
	if len(results) == 0 {
		return Result{}, false, nil
	}
	md := fmt.Sprintf("## A Bing search for '%s' found the following results:\n\n", query) + strings.Join(results, "\n\n")
	return Result{Markdown: md, Title: htmlTitle(doc)}, true, nil
}

// bingTarget decodes a Bing redirect (https://www.bing.com/ck/a?...&u=a1…),
// whose u parameter is the destination in URL-safe base64 after a two-
// character prefix.
func bingTarget(href string) string {
	u, err := url.Parse(href)
	if err != nil {
		return href
	}
	enc := u.Query().Get("u")
	if len(enc) < 3 {
		return href
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(enc[2:], "="))
	if err != nil {
		return href
	}
	return string(b)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	if n.Type != html.ElementNode {
		return false
	}
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func findNode(n *html.Node, match func(*html.Node) bool) *html.Node {
	if match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := findNode(c, match); f != nil {
			return f
		}
	}
	return nil
}

func findNodes(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if match(n) {
			out = append(out, n)
			return // not inside a match
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func removeNodes(n *html.Node, match func(*html.Node) bool) {
	for _, m := range findNodes(n, match) {
		if m.Parent != nil {
			m.Parent.RemoveChild(m)
		}
	}
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

var youtubeWatch = regexp.MustCompile(`^https?://(www\.|m\.)?(youtube\.com/(watch|shorts/)|youtu\.be/)`)

// youtubeVideo keeps a YouTube watch page's video details: title, channel,
// length, views, date, keywords and description, from the player data the
// page embeds. (A transcript would take a further request, which a
// converter does not make.)
func youtubeVideo(doc *html.Node, raw []byte, pageURL string) (Result, bool) {
	if !youtubeWatch.MatchString(pageURL) {
		return Result{}, false
	}
	var player struct {
		VideoDetails struct {
			Title            string   `json:"title"`
			Author           string   `json:"author"`
			LengthSeconds    string   `json:"lengthSeconds"`
			ViewCount        string   `json:"viewCount"`
			ShortDescription string   `json:"shortDescription"`
			Keywords         []string `json:"keywords"`
		} `json:"videoDetails"`
		Microformat struct {
			Renderer struct {
				PublishDate string `json:"publishDate"`
			} `json:"playerMicroformatRenderer"`
		} `json:"microformat"`
	}
	if i := bytes.Index(raw, []byte("ytInitialPlayerResponse = ")); i >= 0 {
		dec := json.NewDecoder(bytes.NewReader(raw[i+len("ytInitialPlayerResponse = "):]))
		_ = dec.Decode(&player) // the page's other data follows the object
	}
	v := player.VideoDetails
	title := v.Title
	if title == "" {
		title = metaContent(doc, "og:title")
	}
	desc := v.ShortDescription
	if desc == "" {
		desc = metaContent(doc, "og:description")
	}
	if title == "" && desc == "" {
		return Result{}, false
	}
	var fields []string
	add := func(label, val string) {
		if val != "" {
			fields = append(fields, fmt.Sprintf("**%s:** %s", label, val))
		}
	}
	add("Channel", v.Author)
	if s, err := strconv.Atoi(v.LengthSeconds); err == nil && s > 0 {
		add("Duration", formatDuration(time.Duration(s)*time.Second))
	}
	add("Views", v.ViewCount)
	add("Published", player.Microformat.Renderer.PublishDate)
	add("Keywords", strings.Join(v.Keywords, ", "))
	add("URL", pageURL)
	blocks := []string{"# " + title, strings.Join(fields, "\n")}
	if desc != "" {
		blocks = append(blocks, "## Description", desc)
	}
	return Result{Markdown: joinBlocks(blocks), Title: title}, true
}

// metaContent reads a <meta property=… or name=… content=…> tag.
func metaContent(doc *html.Node, key string) string {
	m := findNode(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "meta" && (attr(n, "property") == key || attr(n, "name") == key)
	})
	if m == nil {
		return ""
	}
	return attr(m, "content")
}
