package server

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPage(t *testing.T) {
	md := "one\ntwo\nthree\nfour\nfive\n"
	for _, tc := range []struct {
		name                    string
		offset, limit, maxLines int
		maxBytes                int
		want                    string
	}{
		{"all", 0, 0, 10, 1000, "one\ntwo\nthree\nfour\nfive"},
		{"limit", 2, 2, 10, 1000, "two\nthree\n\n[2 more lines in document. Use offset=4 to continue.]"},
		{"limit to end", 4, 5, 10, 1000, "four\nfive"},
		{"line cap", 0, 0, 2, 1000, "one\ntwo\n\n[Showing lines 1-2 of 5. Use offset=3 to continue.]"},
		{"byte cap", 0, 0, 10, 9, "one\ntwo\n\n[Showing lines 1-2 of 5 (9B limit). Use offset=3 to continue.]"},
		{"long line", 3, 0, 10, 3, "thr\n\n[Line 3 is 5B; showing its first 3B. Use offset=4 to skip it.]"},
	} {
		got, err := page(md, tc.offset, tc.limit, tc.maxLines, tc.maxBytes)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
	if _, err := page(md, 6, 0, 10, 1000); err == nil {
		t.Error("offset past the end: no error")
	}
}

func connect(t *testing.T, opts Options) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(opts).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: ToolName, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("content = %v", res.Content)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestServer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rows.csv")
	var csv strings.Builder
	csv.WriteString("n,sq\n")
	for i := range 10 {
		csv.WriteString(strings.Repeat("x", i) + ",y\n")
	}
	if err := os.WriteFile(path, []byte(csv.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	cs := connect(t, Options{MaxLines: 5})

	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 1 || tools.Tools[0].Name != ToolName || !strings.Contains(tools.Tools[0].Description, "disabled") {
		t.Fatalf("tools = %+v", tools.Tools)
	}

	text, isErr := call(t, cs, map[string]any{"uri": path})
	if isErr || !strings.HasPrefix(text, "| n | sq |\n| --- | --- |\n") ||
		!strings.HasSuffix(text, "[Showing lines 1-5 of 12. Use offset=6 to continue.]") {
		t.Fatalf("first page (error %v):\n%s", isErr, text)
	}
	text, _ = call(t, cs, map[string]any{"uri": "file://" + path, "offset": 11})
	if text != "| xxxxxxxx | y |\n| xxxxxxxxx | y |" {
		t.Fatalf("last page:\n%s", text)
	}

	data := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte("<h1>Hi</h1>"))
	if text, isErr = call(t, cs, map[string]any{"uri": data}); isErr || text != "# Hi" {
		t.Fatalf("data URI (error %v): %q", isErr, text)
	}

	for uri, want := range map[string]string{
		"https://example.com/x.pdf":            "fetching URLs is disabled",
		filepath.Join(dir, "missing"):          "no such file",
		"data:application/octet-stream,%00%01": "unsupported format",
	} {
		text, isErr := call(t, cs, map[string]any{"uri": uri})
		if !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: error %v, text %q; want an error containing %q", uri, isErr, text, want)
		}
	}
}

func TestCacheSeesChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.md")
	cs := connect(t, Options{})
	for _, body := range []string{"first", "second, longer"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if text, _ := call(t, cs, map[string]any{"uri": path}); text != body {
			t.Fatalf("got %q, want %q", text, body)
		}
	}
}
