package convert

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FuzzConvert feeds mutated documents to every converter. Convert turns a
// panic into a "malformed document" error so a bad file cannot crash the
// server, which would also hide parser bugs; here such an error fails.
func FuzzConvert(f *testing.F) {
	for _, dir := range []string{"testdata", "testdata/markitdown", "testdata/poi"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, path := range files {
			if data, err := os.ReadFile(path); err == nil && len(data) < 2<<20 {
				f.Add(filepath.Ext(path), data)
			}
		}
	}
	f.Fuzz(func(t *testing.T, ext string, data []byte) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		start := time.Now()
		_, err := Convert(ctx, Input{Name: "fuzz" + ext, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if err != nil && strings.Contains(err.Error(), "malformed document") {
			t.Fatalf("converter panicked: %v", err)
		}
		// A small file must not take long: slowness is a way to stall a server.
		if d := time.Since(start); d > 3*time.Second && len(data) < 1<<20 {
			t.Fatalf("%s file of %d bytes took %s", ext, len(data), d)
		}
	})
}
