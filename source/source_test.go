package source

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func contents(t *testing.T, d *Document) string {
	t.Helper()
	b, err := io.ReadAll(io.NewSectionReader(d.Reader, 0, d.Size))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestData(t *testing.T) {
	for uri, want := range map[string]string{
		"data:text/plain;base64,aGk=": "hi",
		"data:text/plain;base64,aGk":  "hi",
		"data:,a%20b":                 "a b",
	} {
		d, err := Open(context.Background(), uri, Options{})
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		if got := contents(t, d); got != want {
			t.Errorf("%s = %q, want %q", uri, got, want)
		}
	}
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a b.txt")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, uri := range []string{path, "file://" + filepath.ToSlash(path), "file://localhost" + filepath.ToSlash(path)} {
		d, err := Open(context.Background(), uri, Options{})
		if err != nil {
			t.Fatalf("%s: %v", uri, err)
		}
		if contents(t, d) != "x" || d.Key == "" {
			t.Errorf("%s: wrong document", uri)
		}
		d.Close()
	}
	if _, err := Open(context.Background(), "file://elsewhere/etc/passwd", Options{}); err == nil {
		t.Error("remote file URI opened")
	}
	if _, err := Open(context.Background(), filepath.Dir(path), Options{}); err == nil {
		t.Error("directory opened")
	}
}

func TestFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "<p>hi</p>")
	}))
	defer srv.Close()

	if _, err := Open(context.Background(), srv.URL+"/doc", Options{}); !errors.Is(err, ErrFetchDisabled) {
		t.Fatalf("fetch without permission: %v", err)
	}
	d, err := Open(context.Background(), srv.URL+"/doc", Options{AllowFetch: true})
	if err != nil {
		t.Fatal(err)
	}
	if d.MIME != "text/html" || !strings.HasSuffix(d.Name, "/doc") || contents(t, d) != "<p>hi</p>" {
		t.Errorf("fetched %+v", d.Input)
	}
	if _, err := Open(context.Background(), srv.URL+"/missing", Options{AllowFetch: true}); err == nil {
		t.Error("404 did not fail")
	}
}
