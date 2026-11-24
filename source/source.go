// Package source opens the documents docsight converts: local paths, file:
// and data: URIs, and, when allowed, http(s) URLs.
package source

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddombrow/malachi-docsight/convert"
)

// MaxFetch bounds how much a fetched document may be.
const MaxFetch = 256 << 20

// ErrFetchDisabled is returned for an http(s) URL when fetching is off.
var ErrFetchDisabled = errors.New("fetching URLs is disabled; start docsight with -allow-fetch to enable it")

// Options says what Open may reach.
type Options struct {
	// AllowFetch lets Open fetch http and https URLs. Off by default: a
	// document server should not reach the network unless its user says so.
	AllowFetch bool
	// Client fetches URLs; nil uses a client with a one-minute timeout.
	Client *http.Client
}

// Document is an opened document, ready to convert.
type Document struct {
	convert.Input
	// Key identifies this version of the document, for caching its
	// conversion: a file's path, size and modification time, or a URL.
	// It is empty when the document should not be cached.
	Key   string
	close func() error
}

// Close releases the document.
func (d *Document) Close() error {
	if d.close == nil {
		return nil
	}
	return d.close()
}

// Open opens uri: a file path (absolute, or relative to the working
// directory), or a file:, data:, http: or https: URI.
func Open(ctx context.Context, uri string, opts Options) (*Document, error) {
	if uri == "" {
		return nil, errors.New("no document given")
	}
	scheme, rest, ok := strings.Cut(uri, ":")
	// A one-letter scheme is a Windows drive, not a URI.
	if !ok || len(scheme) < 2 || strings.ContainsAny(scheme, `/\`) {
		return openFile(uri)
	}
	switch strings.ToLower(scheme) {
	case "file":
		u, err := url.Parse(uri)
		if err != nil {
			return nil, fmt.Errorf("bad file URI: %w", err)
		}
		if u.Host != "" && u.Host != "localhost" {
			return nil, fmt.Errorf("file URI names host %q; only local files can be read", u.Host)
		}
		return openFile(u.Path)
	case "data":
		return openData(rest)
	case "http", "https":
		if !opts.AllowFetch {
			return nil, ErrFetchDisabled
		}
		return fetch(ctx, uri, opts.Client)
	}
	return openFile(uri)
}

func openFile(path string) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if info.IsDir() {
		f.Close()
		return nil, fmt.Errorf("%s is a directory", path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return &Document{
		Input: convert.Input{Name: path, Reader: f, Size: info.Size()},
		Key:   fmt.Sprintf("file:%s:%d:%d", abs, info.Size(), info.ModTime().UnixNano()),
		close: f.Close,
	}, nil
}

// openData decodes the part of a data: URI after the scheme (RFC 2397).
func openData(rest string) (*Document, error) {
	header, payload, ok := strings.Cut(rest, ",")
	if !ok {
		return nil, errors.New("bad data URI: no comma before the data")
	}
	mime, isBase64 := header, false
	if m, ok := strings.CutSuffix(header, ";base64"); ok {
		mime, isBase64 = m, true
	}
	var b []byte
	var err error
	if isBase64 {
		b, err = base64.StdEncoding.DecodeString(payload)
		if err != nil {
			b, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(payload, "="))
		}
	} else {
		var s string
		s, err = url.PathUnescape(payload)
		b = []byte(s)
	}
	if err != nil {
		return nil, fmt.Errorf("bad data URI: %w", err)
	}
	return &Document{Input: convert.Input{MIME: mime, Reader: bytes.NewReader(b), Size: int64(len(b))}}, nil
}

func fetch(ctx context.Context, uri string, client *http.Client) (*Document, error) {
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "docsight")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", uri, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetch+1))
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", uri, err)
	}
	if len(b) > MaxFetch {
		return nil, fmt.Errorf("fetch %s: larger than %d MB", uri, MaxFetch>>20)
	}
	return &Document{
		Input: convert.Input{
			Name:   resp.Request.URL.String(), // the final URL, after redirects
			MIME:   resp.Header.Get("Content-Type"),
			Reader: bytes.NewReader(b),
			Size:   int64(len(b)),
		},
		Key: "url:" + uri,
	}, nil
}
