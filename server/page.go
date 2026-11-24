package server

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Default output limits, the same as malachi's read tool so a model sees one
// convention for paging through long text.
const (
	MaxLines = 2000
	MaxBytes = 50 << 10
)

// page returns lines [offset, offset+limit) of md (1-based; zero means from
// the start, or no limit) cut further to maxLines and maxBytes, with a note
// saying how to continue when anything is left.
func page(md string, offset, limit, maxLines, maxBytes int) (string, error) {
	lines := strings.Split(strings.TrimSuffix(md, "\n"), "\n")
	total := len(lines)
	if offset < 1 {
		offset = 1
	}
	if offset > total {
		return "", fmt.Errorf("offset %d is past the end of the document (%d lines)", offset, total)
	}
	start := offset - 1
	end := total
	if limit > 0 {
		end = min(total, start+limit)
	}
	end = min(end, start+maxLines)

	var b strings.Builder
	shown := 0
	for i := start; i < end; i++ {
		line := lines[i]
		sep := 0
		if shown > 0 {
			sep = 1
		}
		if b.Len()+sep+len(line) > maxBytes {
			if shown == 0 {
				// One line alone is over the limit, as in minified JSON or
				// HTML: show its start rather than nothing.
				fmt.Fprintf(&b, "%s\n\n[Line %d is %s; showing its first %s. Use offset=%d to skip it.]",
					cutUTF8(line, maxBytes), i+1, size(len(line)), size(maxBytes), i+2)
				return b.String(), nil
			}
			break
		}
		if sep > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		shown++
	}
	last := start + shown // 1-based number of the last line shown
	switch {
	case last == total:
	case shown < end-start:
		fmt.Fprintf(&b, "\n\n[Showing lines %d-%d of %d (%s limit). Use offset=%d to continue.]",
			offset, last, total, size(maxBytes), last+1)
	case limit == 0 || end-start < limit:
		fmt.Fprintf(&b, "\n\n[Showing lines %d-%d of %d. Use offset=%d to continue.]", offset, last, total, last+1)
	default:
		fmt.Fprintf(&b, "\n\n[%d more lines in document. Use offset=%d to continue.]", total-last, last+1)
	}
	return b.String(), nil
}

func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func size(n int) string {
	if n < 1<<10 {
		return fmt.Sprintf("%dB", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
}
