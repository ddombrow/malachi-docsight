#!/bin/sh
# Fetch the PDFs in pdf.js's test corpus (mozilla/pdf.js, test/pdfs) into
# DIR, at the pinned commit (or PDFJS_REF, a commit or branch), for local
# golden testing:
#
#   pdf/testdata/fetch_pdfjs.sh DIR
#   venv/bin/python -I pdf/testdata/gen_pdfminer.py DIR
#   DOCSIGHT_PDF_CORPUS=DIR go test ./pdf/...
#
# The PDFs come from many sources under many licenses, so they are not
# committed here. Only files in the repository are copied; the corpus's
# .link files, which name PDFs hosted elsewhere, are skipped.
# `go tool task corpus-pdf` runs this and the rest.
set -eu
dir=${1:?usage: fetch_pdfjs.sh DIR}
ref=${PDFJS_REF:-32fb05b3b7216a9d9f496284392f04a5601266fb}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$tmp" init --quiet pdf.js
git -C "$tmp/pdf.js" remote add origin https://github.com/mozilla/pdf.js.git
git -C "$tmp/pdf.js" sparse-checkout set test/pdfs
git -C "$tmp/pdf.js" fetch --quiet --depth 1 --filter=blob:none origin "$ref"
git -C "$tmp/pdf.js" checkout --quiet FETCH_HEAD
mkdir -p "$dir"
find "$tmp/pdf.js/test/pdfs" -maxdepth 1 -name '*.pdf' -exec cp {} "$dir/" \;
git -C "$tmp/pdf.js" rev-parse HEAD >"$dir/PDFJS_COMMIT"
echo "$(find "$dir" -name '*.pdf' | wc -l) PDFs in $dir (pdf.js $(cat "$dir/PDFJS_COMMIT"))"
