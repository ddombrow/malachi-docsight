#!/bin/sh
# Fetch the PDFs in pdf.js's test corpus (mozilla/pdf.js, test/pdfs) into
# DIR, for local golden testing:
#
#   pdf/testdata/fetch_pdfjs.sh DIR
#   venv/bin/python -I pdf/testdata/gen_pdfminer.py DIR
#   DOCSIGHT_PDF_CORPUS=DIR go test ./pdf/...
#
# The PDFs come from many sources under many licenses, so they are not
# committed here. Only files in the repository are copied; the corpus's
# .link files, which name PDFs hosted elsewhere, are skipped.
set -eu
dir=${1:?usage: fetch_pdfjs.sh DIR}
ref=${PDFJS_REF:-master}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git clone --quiet --depth 1 --branch "$ref" --filter=blob:none --sparse \
	https://github.com/mozilla/pdf.js.git "$tmp/pdf.js"
git -C "$tmp/pdf.js" sparse-checkout set test/pdfs
mkdir -p "$dir"
find "$tmp/pdf.js/test/pdfs" -maxdepth 1 -name '*.pdf' -exec cp {} "$dir/" \;
git -C "$tmp/pdf.js" rev-parse HEAD > "$dir/PDFJS_COMMIT"
echo "$(find "$dir" -name '*.pdf' | wc -l) PDFs in $dir (pdf.js $(cat "$dir/PDFJS_COMMIT"))"
