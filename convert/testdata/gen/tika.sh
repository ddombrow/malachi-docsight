#!/bin/sh
# Record Apache Tika's text for documents, for TestTika: tika.sh JAR OUT FILE...
# writes OUT/<file name>.txt for each FILE (a folder stands for the files
# in it) and, last, OUT/TIKA_VERSION. OCR is off,
# so Tika reports the text a document stores, not what Tesseract reads in
# its pictures. Regenerate the fixtures' goldens with:
#
#   convert/testdata/gen/tika.sh tika-app.jar convert/testdata/tika \
#     convert/testdata/poi/*.doc convert/testdata/poi/*.ppt \
#     convert/testdata/markitdown/*.docx convert/testdata/markitdown/*.pptx \
#     convert/testdata/markitdown/*.xlsx convert/testdata/markitdown/*.xls \
#     convert/testdata/markitdown/*.msg convert/testdata/biff8.xls
set -eu
jar=$1 out=$2
shift 2
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/in" "$work/out" "$out"
add() {
	name=$(basename "$1")
	[ -e "$work/in/$name" ] && { echo "tika.sh: two files named $name" >&2; exit 1; }
	cp "$1" "$work/in/$name"
}
for f in "$@"; do
	if [ -d "$f" ]; then
		for g in "$f"/*; do [ -f "$g" ] && add "$g"; done
	else
		add "$f"
	fi
done
cat >"$work/config.xml" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<properties>
  <parsers>
    <parser class="org.apache.tika.parser.DefaultParser">
      <parser-exclude class="org.apache.tika.parser.ocr.TesseractOCRParser"/>
    </parser>
  </parsers>
</properties>
XML
java -jar "$jar" --config="$work/config.xml" -t -i "$work/in" -o "$work/out" >/dev/null 2>&1 || true
for f in "$work/in"/*; do
	name=$(basename "$f")
	if [ -f "$work/out/$name.txt" ]; then
		cp "$work/out/$name.txt" "$out/$name.txt"
	else
		echo "tika.sh: no text for $name" >&2
	fi
done
java -jar "$jar" --version >"$out/TIKA_VERSION"
