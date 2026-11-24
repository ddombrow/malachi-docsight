package extract

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/ddombrow/malachi-docsight/pdf"
	"github.com/ddombrow/malachi-docsight/pdf/layout"
)

// TestCorpusRobust runs every PDF in DOCSIGHT_PDF_CORPUS through opening,
// extraction and layout, golden or not: none may panic, and none may take
// unreasonably long. Files that fail to open are fine; files built to break
// readers are the point of the corpus.
func TestCorpusRobust(t *testing.T) {
	dir := os.Getenv("DOCSIGHT_PDF_CORPUS")
	if dir == "" {
		t.Skip("DOCSIGHT_PDF_CORPUS not set")
	}
	var opened, failed int
	var slow []string
	for _, name := range corpusFiles(t, dir) {
		start := time.Now()
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: panic: %v\n%s", name, r, debug.Stack())
					err = fmt.Errorf("panic")
				}
			}()
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			doc, err := pdf.OpenBytes(data, passwords[name])
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			e := New(doc)
			for i, p := range doc.Pages() {
				lp, err := e.Page(ctx, p, i+1)
				if err != nil && !errors.Is(err, context.DeadlineExceeded) {
					t.Logf("%s page %d: %v", name, i+1, err)
				}
				layout.Analyze(lp, layout.DefaultParams)
				if ctx.Err() != nil {
					return ctx.Err()
				}
			}
			return nil
		}()
		if err != nil {
			failed++
			if !strings.Contains(err.Error(), "panic") {
				t.Logf("%s: %v", name, err)
			}
		} else {
			opened++
		}
		if d := time.Since(start); d > 5*time.Second {
			slow = append(slow, fmt.Sprintf("%s (%s)", name, d.Round(time.Millisecond)))
		}
	}
	t.Logf("%d read, %d failed to read", opened, failed)
	if len(slow) > 0 {
		t.Errorf("slow files:\n%s", strings.Join(slow, "\n"))
	}
}
