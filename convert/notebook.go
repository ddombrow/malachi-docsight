package convert

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// maxOutput bounds how much of one cell's output a notebook conversion
// keeps: enough for a result or a traceback, not a dumped dataset.
const maxOutput = 4 << 10

// notebook is the part of the Jupyter format (nbformat 4) docsight reads.
type notebook struct {
	Cells    []nbCell `json:"cells"`
	Metadata struct {
		Title      string `json:"title"`
		Kernelspec struct {
			Language string `json:"language"`
		} `json:"kernelspec"`
		LanguageInfo struct {
			Name string `json:"name"`
		} `json:"language_info"`
	} `json:"metadata"`
	NBFormat *int `json:"nbformat"`
}

type nbCell struct {
	CellType string     `json:"cell_type"`
	Source   multiline  `json:"source"`
	Outputs  []nbOutput `json:"outputs"`
}

type nbOutput struct {
	OutputType string               `json:"output_type"`
	Name       string               `json:"name"` // stream: stdout or stderr
	Text       multiline            `json:"text"`
	Data       map[string]multiline `json:"data"`
	EName      string               `json:"ename"`
	EValue     string               `json:"evalue"`
}

// multiline is notebook text, stored as a string or a list of lines.
type multiline string

func (m *multiline) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*m = multiline(s)
		return nil
	}
	var lines []string
	if err := json.Unmarshal(b, &lines); err != nil {
		return nil // not text (an image's data, say): ignore it
	}
	*m = multiline(strings.Join(lines, ""))
	return nil
}

// isNotebook tells a Jupyter notebook from other JSON.
func isNotebook(b []byte) bool {
	var nb notebook
	return json.Unmarshal(b, &nb) == nil && nb.NBFormat != nil && nb.Cells != nil
}

// convertNotebook renders markdown cells as they are, code cells as fenced
// code in the notebook's language, and their text outputs (results,
// printed output, errors) as fenced output blocks.
func convertNotebook(_ context.Context, in Input) (Result, error) {
	b, err := readAll(in)
	if err != nil {
		return Result{}, err
	}
	var nb notebook
	if err := json.Unmarshal(b, &nb); err != nil {
		return Result{}, fmt.Errorf("notebook: %w", err)
	}
	lang := nb.Metadata.LanguageInfo.Name
	if lang == "" {
		lang = nb.Metadata.Kernelspec.Language
	}
	if lang == "" {
		lang = "python"
	}
	title := nb.Metadata.Title
	var blocks []string
	for _, c := range nb.Cells {
		src := strings.TrimRight(string(c.Source), "\n")
		switch c.CellType {
		case "markdown":
			blocks = append(blocks, src)
			if title == "" {
				for _, line := range strings.Split(src, "\n") {
					if t, ok := strings.CutPrefix(line, "# "); ok {
						title = strings.TrimSpace(t)
						break
					}
				}
			}
		case "code":
			blocks = append(blocks, fence(lang, src))
			if out := cellOutput(c.Outputs); out != "" {
				blocks = append(blocks, "Output:\n\n"+fence("", out))
			}
		case "raw":
			blocks = append(blocks, fence("", src))
		}
	}
	return Result{Markdown: joinBlocks(blocks), Title: title}, nil
}

func cellOutput(outputs []nbOutput) string {
	var parts []string
	for _, o := range outputs {
		switch o.OutputType {
		case "stream":
			parts = append(parts, string(o.Text))
		case "execute_result", "display_data":
			if t, ok := o.Data["text/plain"]; ok {
				parts = append(parts, string(t))
			} else if _, ok := o.Data["image/png"]; ok {
				parts = append(parts, "[image]")
			}
		case "error":
			parts = append(parts, o.EName+": "+o.EValue)
		}
	}
	for i := range parts {
		parts[i] = strings.TrimRight(parts[i], "\n")
	}
	out := strings.Join(parts, "\n")
	if len(out) > maxOutput {
		out = cutUTF8(out, maxOutput) + "\n… (output truncated)"
	}
	return out
}

// fence wraps text in a code fence long enough not to be closed by any
// backtick run inside it.
func fence(lang, text string) string {
	ticks := "```"
	for strings.Contains(text, ticks) {
		ticks += "`"
	}
	return ticks + lang + "\n" + text + "\n" + ticks
}

func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
