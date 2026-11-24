package convert

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Bounds on what a ZIP archive may make docsight do, against zip bombs and
// archives of archives.
const (
	maxEntries  = 1000
	maxUnzipped = 512 << 20 // all entries together
	maxNesting  = 3
)

type nestingKey struct{}

// convertZip converts each file in an archive in turn, under a heading with
// its path. Files no converter handles are listed, not converted.
func convertZip(ctx context.Context, in Input) (Result, error) {
	depth, _ := ctx.Value(nestingKey{}).(int)
	if depth >= maxNesting {
		return Result{}, fmt.Errorf("zip: archives nested more than %d deep", maxNesting)
	}
	ctx = context.WithValue(ctx, nestingKey{}, depth+1)
	p, err := openPkg(in)
	if err != nil {
		return Result{}, err
	}
	name := in.Name
	if name == "" {
		name = "(archive)"
	}
	blocks := []string{fmt.Sprintf("Content from the zip file `%s`:", path.Base(nameWithoutQuery(name)))}
	var skipped []string
	total := 0
	for i, f := range p.zr.File {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if strings.HasSuffix(f.Name, "/") || strings.HasPrefix(path.Base(f.Name), ".") || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		if i >= maxEntries {
			skipped = append(skipped, fmt.Sprintf("… and %d more files", len(p.zr.File)-i))
			break
		}
		data, err := p.read(f.Name)
		if err == nil && total+len(data) > maxUnzipped {
			err = fmt.Errorf("archive unpacks to more than %d MB", maxUnzipped>>20)
		}
		if err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%v)", f.Name, err))
			continue
		}
		total += len(data)
		res, err := Convert(ctx, Input{Name: f.Name, Reader: bytes.NewReader(data), Size: int64(len(data))})
		switch {
		case errors.Is(err, ErrUnsupported), errors.Is(err, ErrNoText):
			skipped = append(skipped, f.Name)
			continue
		case err != nil:
			skipped = append(skipped, fmt.Sprintf("%s (%v)", f.Name, err))
			continue
		}
		blocks = append(blocks, "## File: "+f.Name+"\n\n"+res.Markdown)
	}
	if len(skipped) > 0 {
		blocks = append(blocks, "## Not converted\n\n- "+strings.Join(skipped, "\n- "))
	}
	return Result{Markdown: joinBlocks(blocks)}, nil
}
