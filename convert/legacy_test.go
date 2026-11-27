package convert

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Word and PowerPoint 97-2003 files from Apache POI's test corpus
// (testdata/poi), with what POI's own extractor tests expect of them. A
// string starting with "!" must not appear.
func TestLegacyOffice(t *testing.T) {
	for file, wants := range map[string][]string{
		// POI's TestWordExtractor: each paragraph, and bold/italic runs.
		"test2.doc": {"This is a simple word document\n\nIt has a number of paragraphs in it\n\n" +
			"Some of them even feature **bold**, *italic* and underlined text\n\nThis bit is in a different font and size\n\n" +
			"This bit features some red text.\n\nIt is otherwise very very boring."},
		// Footnotes, endnotes and comments, as Markdown footnotes.
		"footnote.doc": {"[^1]: TestFootnote", "[^e2]: TestEndnote", "[^c3]: TestComment", "Test text[^1]"},
		// All Caps formatting changes the text shown.
		"capitalized.doc": {"The following word is: CAPITALIZED."},
		// A Heading 1 paragraph, found by its built-in style, whose style
		// sheet is at offset 0 of the table stream.
		"NoHeadFoot.doc": {"\n\n# HEADING TEXT\n\n"},
		// Stream names in lower case: compound file names ignore case.
		"47950_lower.doc":  {"This is a sample Word document"},
		"simple-table.doc": {"| Cell 1,1 | Cell 1,2 | Cell 1,3 |\n| --- | --- | --- |\n| Cell 2,1 | Cell 2,2 | Cell 2,3 |\n\nThis text is below the table."},
		// POI's TestExtractor: slide text, titles, notes.
		"basic_test_ppt_file.ppt": {"<!-- Slide number: 1 -->\n# This is a test title\n\nThis is a test subtitle\nThis is on page 1",
			"<!-- Slide number: 2 -->\n# This is the title on page 2"},
		"SampleShow.ppt":   {"### Notes:\nI am the notes of the first slide", "### Notes:\nThese are the notes of the 2nd slide"},
		"with_textbox.ppt": {"Hello, World!!!", "I am just a poor boy", "This is Times New Roman", "Plain Text"},
		// Embedded objects, converted in place: in a .doc, an object is
		// anchored by an EMBED field whose separator names its storage.
		"word_with_embeded.doc": {"**Embedded Excel workbook:**\n\n## Sheet1\n\n| Test excel file |\n| --- |\n| This is the first file |",
			"| Another excel file |", "**Embedded Word document:**", "I am document 1", "**Embedded PowerPoint presentation:**"},
		// OOXML documents wrapped in Package streams.
		"word_with_embeded_ooxml.doc": {"**Embedded Excel workbook:**\n\n## Sheet1\n\n| The quick brown fox jumps over the lazy dog |",
			"**Embedded PowerPoint presentation:**\n\n<!-- Slide number: 1 -->\n# The quick brown fox jumps over the lazy dog",
			"**Embedded Word document:**"},
		// In a .ppt, a shape refers to an object stored, compressed, as a
		// compound file. POI's test expects these six objects' text.
		"ppt_with_embeded.ppt": {"I am a sample document\n\nNot much on me\n\nI am document 1", "I am document 2",
			"# Sample PowerPoint file\n\nThis is the 1st file", "This is the 2nd file",
			"| Test excel file |\n| --- |\n| This is the first file |", "| Another excel file |"},
		// Lists, from the list tables: bulleted or numbered by each level's
		// format, nested by level, numbered on from the paragraph's style.
		"Lists.doc": {"- Unordered list 1\n- UL 2\n- UL 3", "1. Ordered list 1\n2. OL 2\n3. OL 3",
			"- ML 1:2\n    - ML 2:1", "        - ML 3:1\n            - ML 4:1",
			"2. OL 2\n    1. OL 2.1\n    2. OL 2.2\n        1. OL 2.2.1\n        2. OL 2.2.2\n            1. OL 2.2.2.1\n        3. OL 2.2.3\n3. OL 3",
			"!- Indented once"},
		// Tracked changes: deleted text ("ile" of "Whenile", a deleted
		// sentence) is left out, inserted text kept.
		"MarkAuthorsTable.doc": {"When the overall framework avoids", "A. I Project Management Team Model",
			"!Whenile", "!IThe Project", "!The two top level models"},
		// Text boxes: their stories, placed at the shape anchoring them,
		// here a table of contact details.
		"Bug46817.doc": {"| Gmina Cekcyn | Elżbieta Czubak, Teresa Jaśtak |", "| ekomel@ekomel.com.pl | ww.ekomel.com.pl |"},
		// A PowerPoint 95 file with the 97 version stored beside it.
		"bug56240.ppt": {"<!-- Slide number: 1 -->"},
	} {
		data, err := os.ReadFile("testdata/poi/" + file)
		if err != nil {
			t.Fatal(err)
		}
		md := conv(t, file, data).Markdown
		for _, w := range wants {
			if absent, ok := strings.CutPrefix(w, "!"); ok {
				if strings.Contains(md, absent) {
					t.Errorf("%s: has %q in:\n%s", file, absent, md)
				}
			} else if !strings.Contains(md, w) {
				t.Errorf("%s: missing %q in:\n%s", file, w, md)
			}
		}
	}
	// Encrypted Office files say so, and are not "needs a password":
	// a password would not help.
	for _, file := range []string{"password_password_cryptoapi.doc", "Password_Protected-hello.ppt"} {
		data, _ := os.ReadFile("testdata/poi/" + file)
		_, err := Convert(context.Background(), Input{Name: file, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if !errors.Is(err, ErrUnsupported) || errors.Is(err, ErrPasswordRequired) || !strings.Contains(err.Error(), "password-protected") {
			t.Errorf("%s: %v", file, err)
		}
	}
}

// TestLegacyCorpus runs every .doc and .ppt under DOCSIGHT_POI_CORPUS
// (a checkout of Apache POI's test-data) through Convert: none may panic
// or be slow. Old formats and broken files fail cleanly.
func TestLegacyCorpus(t *testing.T) {
	dir := os.Getenv("DOCSIGHT_POI_CORPUS")
	if dir == "" {
		t.Skip("DOCSIGHT_POI_CORPUS not set")
	}
	read, failed := 0, 0
	filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || !(strings.HasSuffix(path, ".doc") || strings.HasSuffix(path, ".ppt")) {
			return nil
		}
		data, _ := os.ReadFile(path)
		start := time.Now()
		_, err = Convert(context.Background(), Input{Name: path, Reader: bytes.NewReader(data), Size: int64(len(data))})
		if err != nil && strings.Contains(err.Error(), "malformed document") {
			t.Errorf("%s: panicked: %v", path, err)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("%s: took %s", path, d)
		}
		if err == nil {
			read++
		} else {
			failed++
		}
		return nil
	})
	t.Logf("%d read, %d failed cleanly", read, failed)
	if read+failed == 0 {
		t.Fatalf("no .doc or .ppt files in %s", dir) // a corpus named but missing must not pass
	}
}
