# docsight Agent Instructions

docsight converts documents to Markdown for language models, as a Go
library, a CLI, and an MCP server. It plays the part of Microsoft's
markitdown (and markitdown-mcp) in the malachi ecosystem: format conversion
lives here so the malachi harness doesn't carry it.

## Packages

```text
convert/      the library: Detect picks a format (MIME, then extension, then
              content), Convert dispatches to one converter per format.
              Imports pdf/... and internal/cfb only.
internal/cfb  Compound File Binary (OLE2) reader, under .doc, .ppt, .xls and .msg.
pdf/...       PDF text extraction, a port of pdfminer.six (see pdf/README.md):
              pdf (syntax), pdf/font, pdf/extract (interpreter), pdf/layout,
              pdf/table (ruled tables, a port of pdfplumber's TableFinder).
              Imports nothing else in this module.
source/       opens what the tool is given: paths, file:, data:, and http(s)
              (only with AllowFetch). Imports convert.
server/       the MCP server (official go-sdk): the convert_to_markdown tool,
              paging, and a small cache of recent conversions. Imports convert, source.
cmd/docsight  `docsight FILE|URI|-` prints Markdown; `docsight mcp` serves stdio.
```

## Conventions

- Pure Go, no cgo: docsight ships as one static binary.
- OOXML (docx/pptx/xlsx) and EPUB are parsed by hand from their XML parts
  (`convert/zippart.go`), not with format SDKs. Look up elements by local
  name, but relationship ids with `node.rid()`: `id` and `r:id` can sit on
  the same element.
- Converters read untrusted files. Bound every read (`maxPart`, `maxText`,
  `source.MaxFetch`); `Convert` recovers parser panics into errors.
- Keep Markdown meaningful, not decorative: headings, lists, tables, links,
  emphasis, slide/page markers (`<!-- Slide number: N -->`, `<!-- Page N -->`).
  Drop fonts, colors and positions.
- The tool's name and `uri` argument match markitdown-mcp. Its paging
  (`offset`/`limit`, 2000 lines / 50KB, "Use offset=N to continue.") matches
  malachi's read tool. Keep both compatible.
- Network access is the user's decision: fetching stays off unless
  `-allow-fetch` is passed. A tool argument must never turn it on.
- Test fixtures are built in code (`convert/fixtures_test.go`), not
  committed binaries, so each test shows exactly the XML it exercises.
  The exceptions are real files whose structure code can't reasonably
  build: `convert/testdata/markitdown` (markitdown's test files and
  must/must-not vectors, the bar for format support; a style-only
  difference is listed in `equivalents` with its reason), Apache POI's
  `.doc` and `.ppt` files with POI's expectations (`convert/testdata/poi`;
  the full POI corpus via `DOCSIGHT_POI_CORPUS`), Apache Tika's text
  for the Office fixtures (`convert/testdata/tika`, recorded with OCR off
  by `gen/tika.sh`; `TestTika` scores docsight's words against it, and
  `DOCSIGHT_TIKA_CORPUS`/`DOCSIGHT_TIKA_TEXT` run a whole corpus; a
  fixture over its limits is listed in `tikaExceptions` with its reason),
  generated fixtures with their scripts in `convert/testdata/gen`, and PDF:
  `pdf/testdata/pdfminer` holds real sample files
  with goldens recorded by pdfminer.six (`gen_pdfminer.py`). Extraction
  must match them; a deliberate difference is listed in
  `pdf/extract/golden_test.go` with its reason and pinned by a unit test,
  never tolerated by loosening the comparison.
- Port from pdfminer.six and pdfplumber (both MIT). mupdf is AGPL: use it to understand a file,
  never as code to copy or port.
- Converters never fetch: a document is converted from its bytes alone.
- `FuzzConvert` fails on any recovered panic or slow conversion; run it
  (`go test ./convert -run '^$' -fuzz FuzzConvert -fuzztime 2m`) after
  touching a parser.
- Run `go tool task lint test` before committing. Keep commits atomic.
- CI (`.github/workflows/ci.yml`) runs lint, tests, a minute of fuzzing
  and `go tool task dist` on every push to main and every pull request.
  `corpus.yml` runs the large corpora, weekly and when the converters
  change: `go tool task corpus-office` (POI's Office files: robustness,
  and Tika's text within `tikaCorpusLimits`) and `corpus-pdf` (pdf.js and
  pdfplumber against pdfminer.six and pdfplumber). Both fetch at pinned
  versions into `.corpus/` and record what is missing, so a local run
  checks exactly what CI does; nothing depends on a local copy.
  To release, write the notes as an annotated tag's message and push the
  tag (`git tag -a vX.Y.Z --cleanup=verbatim -F notes.md`: the whole
  message, first line included, becomes the notes, and without
  `--cleanup=verbatim` git drops the `## ` headings as comments):
  `.github/workflows/release.yml` tests it, builds the archives with
  `go tool task dist`, and publishes them.
