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
# Tika's batch mode can stop early when its worker crashes (on CI's runners
# it has stopped after a third of the files), so it runs on two threads
# with room to restart, and again on whatever got no text, up to 3 times.
: >"$work/tika.log"
cp -R "$work/in" "$work/todo"
for pass in 1 2 3; do
	java -jar "$jar" --config="$work/config.xml" -t -numConsumers 2 -maxRestarts 100 -JXmx2g \
		-i "$work/todo" -o "$work/out" >>"$work/tika.log" 2>&1 || true
	for f in "$work/todo"/*; do
		if [ -f "$work/out/$(basename "$f").txt" ]; then rm "$f"; fi
	done
	left=$(ls "$work/todo" | wc -l)
	if [ "$left" -eq 0 ]; then break; fi
	if [ "$pass" -lt 3 ]; then
		echo "tika.sh: pass $pass left $left files without text; trying them again" >&2
	fi
done
total=0 missing=0
for f in "$work/in"/*; do
	name=$(basename "$f")
	total=$((total + 1))
	if [ -f "$work/out/$name.txt" ]; then
		cp "$work/out/$name.txt" "$out/$name.txt"
	else
		missing=$((missing + 1))
	fi
done
echo "tika.sh: text for $((total - missing)) of $total files in $out"
# A broken file gets no text; most files getting none means Tika itself
# failed. Then TIKA_VERSION, which marks the recording done, is not written.
if [ "$missing" -gt 0 ]; then
	echo "tika.sh: the end of Tika's log:" >&2
	tail -n 40 "$work/tika.log" >&2
fi
if [ $((missing * 10)) -gt "$total" ]; then
	echo "tika.sh: no text for $missing of $total files: Tika failed" >&2
	exit 1
fi
java -jar "$jar" --version >"$out/TIKA_VERSION"
