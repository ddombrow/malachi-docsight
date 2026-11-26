// Package server serves document conversion as an MCP tool.
package server

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ddombrow/malachi-docsight/convert"
	"github.com/ddombrow/malachi-docsight/source"
)

// ToolName is the tool's name, the same as markitdown-mcp's so clients and
// prompts written for that work unchanged.
const ToolName = "convert_to_markdown"

// Options configures a server.
type Options struct {
	Version string
	Source  source.Options
	// MaxLines and MaxBytes bound one call's output; zero uses the defaults.
	MaxLines, MaxBytes int
}

// Args are the tool's arguments.
type Args struct {
	URI    string `json:"uri" jsonschema:"the document: a file path, or a file:, data:, http: or https: URI"`
	Offset int    `json:"offset,omitempty" jsonschema:"line of the converted Markdown to start from (1-based)"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum number of lines to return"`
	// Password is for an encrypted PDF. It passes through the model, so it
	// is only ever one the user typed.
	Password string `json:"password,omitempty" jsonschema:"password for an encrypted PDF, only one the user has given you; never guess one"`
}

// maxWrongPasswords is how many wrong passwords one document may be tried
// with before docsight stops trying, so a model cannot guess its way in.
const maxWrongPasswords = 3

// New returns an MCP server with the convert_to_markdown tool.
func New(opts Options) *mcp.Server {
	if opts.MaxLines <= 0 {
		opts.MaxLines = MaxLines
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = MaxBytes
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "docsight", Version: version}, nil)
	h := &handler{opts: opts, cache: newCache(8), wrong: map[string]int{}}
	fetch := "http(s) URLs are disabled on this server"
	if opts.Source.AllowFetch {
		fetch = "http(s) URLs are fetched"
	}
	mcp.AddTool(s, &mcp.Tool{
		Name: ToolName,
		Description: fmt.Sprintf("Convert a document to Markdown: PDF, Word (.docx, .doc), PowerPoint (.pptx, .ppt), Excel (.xlsx, .xls), "+
			"Outlook email (.msg, with attachments), EPUB, HTML (with Wikipedia, YouTube and Bing pages reduced to their content), "+
			"RSS/Atom feeds, Jupyter notebooks, CSV/TSV, JSON, XML, text in any common charset, ZIP archives (each file converted), "+
			"and the metadata of images (EXIF/XMP) and audio/video (tags, duration). Pass a file path, or a file:, data: "+
			"or http(s) URI (%s). Output is cut to %d lines or %dKB, whichever comes first; use offset/limit to page "+
			"through a long document, continuing with offset until complete. Page and slide boundaries are marked with HTML comments. "+
			"An encrypted PDF that needs a password reports so: ask the user for it and call again with password; never guess one.",
			fetch, opts.MaxLines, opts.MaxBytes>>10),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &opts.Source.AllowFetch},
	}, h.convert)
	return s
}

type handler struct {
	opts  Options
	cache *cache

	mu    sync.Mutex
	wrong map[string]int // wrong passwords tried, by document
}

func (h *handler) convert(ctx context.Context, _ *mcp.CallToolRequest, args Args) (*mcp.CallToolResult, any, error) {
	md, err := h.markdown(ctx, args.URI, args.Password)
	if err != nil {
		return nil, nil, err
	}
	out, err := page(md, args.Offset, args.Limit, h.opts.MaxLines, h.opts.MaxBytes)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: out}}}, nil, nil
}

// markdown converts uri, reusing the last conversion of an unchanged
// document so paging through one converts it only once.
func (h *handler) markdown(ctx context.Context, uri, password string) (string, error) {
	doc, err := source.Open(ctx, uri, h.opts.Source)
	if err != nil {
		return "", err
	}
	defer doc.Close()
	id := doc.Key
	if id == "" {
		id = uri // a data: URI is its own identity
	}
	key := doc.Key
	if key != "" && password != "" {
		// A decrypted conversion is only served to a call with the same
		// password; the password itself is not kept.
		sum := sha256.Sum256([]byte(password))
		key += "\x00" + hex.EncodeToString(sum[:])
	}
	if md, ok := h.cache.get(key); ok {
		return md, nil
	}
	if password != "" {
		h.mu.Lock()
		n := h.wrong[id]
		h.mu.Unlock()
		if n >= maxWrongPasswords {
			return "", fmt.Errorf("convert %s: %d wrong passwords already; not trying more. Ask the user to check the password, or to remove it (for instance with qpdf --decrypt)", uri, n)
		}
	}
	doc.Input.Password = password
	res, err := convert.Convert(ctx, doc.Input)
	switch {
	case errors.Is(err, convert.ErrWrongPassword):
		h.mu.Lock()
		h.wrong[id]++
		n := h.wrong[id]
		h.mu.Unlock()
		return "", fmt.Errorf("convert %s: wrong password (%d of %d attempts). Ask the user for the right one; do not guess", uri, n, maxWrongPasswords)
	case errors.Is(err, convert.ErrPasswordRequired):
		return "", fmt.Errorf("convert %s: this PDF is encrypted and needs a password. Ask the user for it, then call again with password", uri)
	case err != nil:
		return "", fmt.Errorf("convert %s: %w", uri, err)
	}
	h.cache.put(key, res.Markdown)
	return res.Markdown, nil
}

// cache keeps the most recent conversions, keyed by document version.
type cache struct {
	mu    sync.Mutex
	max   int
	order *list.List // of string keys, most recent first
	items map[string]*list.Element
	md    map[string]string
}

func newCache(max int) *cache {
	return &cache{max: max, order: list.New(), items: map[string]*list.Element{}, md: map[string]string{}}
}

func (c *cache) get(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return "", false
	}
	c.order.MoveToFront(e)
	return c.md[key], true
}

func (c *cache) put(key, md string) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		c.md[key] = md
		return
	}
	c.items[key] = c.order.PushFront(key)
	c.md[key] = md
	for c.order.Len() > c.max {
		old := c.order.Remove(c.order.Back()).(string)
		delete(c.items, old)
		delete(c.md, old)
	}
}
