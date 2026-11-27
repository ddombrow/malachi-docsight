#!/bin/sh
# Fetch pdfplumber's test PDFs (jsvine/pdfplumber, tests/pdfs) into DIR, at
# the release whose TableFinder pdf/table ports (or PDFPLUMBER_REF):
#
#   pdf/testdata/fetch_pdfplumber.sh DIR
#   venv/bin/python -I pdf/testdata/gen_pdfplumber.py DIR
#   DOCSIGHT_TABLE_CORPUS=DIR go test ./pdf/table
set -eu
dir=${1:?usage: fetch_pdfplumber.sh DIR}
ref=${PDFPLUMBER_REF:-v0.11.11}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$tmp" init --quiet pdfplumber
git -C "$tmp/pdfplumber" remote add origin https://github.com/jsvine/pdfplumber.git
git -C "$tmp/pdfplumber" sparse-checkout set tests/pdfs
git -C "$tmp/pdfplumber" fetch --quiet --depth 1 --filter=blob:none origin "$ref"
git -C "$tmp/pdfplumber" checkout --quiet FETCH_HEAD
mkdir -p "$dir"
find "$tmp/pdfplumber/tests/pdfs" -maxdepth 1 -name '*.pdf' -exec cp {} "$dir/" \;
echo "$ref" >"$dir/PDFPLUMBER_REF"
echo "$(find "$dir" -name '*.pdf' | wc -l) PDFs in $dir (pdfplumber $ref)"
